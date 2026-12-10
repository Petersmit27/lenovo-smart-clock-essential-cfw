// Package esphome is a server for the ESPHome native API, the protocol
// Home Assistant's ESPHome integration speaks: plaintext and Noise framing,
// pairing with a key set over a zero-key Noise session, device info and
// entities with their states.
package esphome

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"log"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	maxConns = 4
	// queued is how many events and voice messages wait for a client: 2 s
	// of microphone audio.
	queued = 64

	idleTimeout     = 2 * time.Minute
	writeTimeout    = 10 * time.Second
	rekeyDelay      = 100 * time.Millisecond
	refusalLogEvery = time.Minute
)

var (
	handshakeTimeout = 20 * time.Second
	pingEvery        = time.Minute
)

// Server answers on one TCP port. Without a key it pairs: it takes
// plaintext and zero-key Noise sessions and lets a Noise client set the key.
// With a key it takes only Noise sessions with that key.
type Server struct {
	// Debugf, when set, gets a line per ignored message.
	Debugf func(format string, args ...any)
	// OnKey gets the key a client sets while the server pairs. When it
	// returns an error the key is refused.
	OnKey func(key []byte) error
	// Voice, when set, gets the voice assistant's messages, from the
	// session's goroutine, and makes the device a voice assistant.
	Voice func(VoiceMessage)
	// FetchWakeWord, when set, installs a wake word that Home Assistant
	// offers and has just made active, from the host from; the session
	// waits for it.
	FetchWakeWord func(ctx context.Context, w ExternalWakeWord, from netip.Addr) error

	mu          sync.Mutex
	entities    []Entity
	device      Device
	key         []byte
	listener    net.Listener
	opened      int
	conns       map[*conn]bool
	states      map[uint32]state
	version     uint64
	lastRefusal time.Time
	subs        []Subscription
	received    map[Subscription]string
	voiceConn   *conn
	voiceConfig VoiceConfig
}

type message struct {
	kind uint16
	body []byte
}

type state struct {
	kind    uint16
	body    []byte
	version uint64
}

func New(device Device, entities ...Entity) *Server {
	return &Server{device: device, entities: entities, conns: map[*conn]bool{}, states: map[uint32]state{}, received: map[Subscription]string{}}
}

// SetEntities replaces the entities. Home Assistant lists them only when
// it connects, so a changed list ends the sessions and it connects again.
func (s *Server) SetEntities(entities ...Entity) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.EqualFunc(entities, s.entities, func(a, b Entity) bool { return a == b }) {
		return
	}
	s.entities = entities
	keys := map[uint32]bool{}
	for _, e := range entities {
		keys[key(e)] = true
	}
	for k := range s.states {
		if !keys[k] {
			delete(s.states, k)
		}
	}
	s.disconnectAll()
}

func (s *Server) SetDevice(d Device) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.device = d
}

// Listen opens the port, or keeps it open, and sets the key: nil pairs.
// A changed key ends the open sessions.
func (s *Server) Listen(addr string, key []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !bytes.Equal(key, s.key) {
		s.key = slices.Clone(key)
		s.dropAll()
	}
	if s.listener != nil {
		return nil
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	s.listener = l
	s.opened++
	go s.accept(l)
	return nil
}

// Close closes the port and ends every session.
func (s *Server) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener != nil {
		s.listener.Close()
		s.listener = nil
	}
	s.key = nil
	s.dropAll()
}

func (s *Server) dropAll() {
	for c := range s.conns {
		c.close()
	}
}

// Clients names the clients that said hello: their own name and address.
func (s *Server) Clients() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var names []string
	for c, hello := range s.conns {
		if hello {
			names = append(names, c.name)
		}
	}
	slices.Sort(names)
	return names
}

// SetSensor records the sensor's value and sends it to the subscribed
// clients when it changed.
func (s *Server) SetSensor(e *Sensor, value float32) {
	k := key(e)
	s.setState(k, typeSensorState, sensorState(k, value))
}

// SetBinarySensor records the binary sensor's state and sends it to the
// subscribed clients when it changed.
func (s *Server) SetBinarySensor(e *BinarySensor, on bool) {
	k := key(e)
	s.setState(k, typeBinarySensorState, binarySensorState(k, on))
}

// Fire sends the event to the clients subscribed now. It is not kept for
// clients that subscribe later, and it is dropped for a client that has
// fallen behind, so it never waits for the network.
func (s *Server) Fire(e *Event, eventType string) {
	body := eventMessage(key(e), eventType)
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.conns {
		if !c.subscribed {
			continue
		}
		select {
		case c.out <- message{typeEvent, body}:
		default:
			s.debugf("esphome: event %s %s for %s dropped, the client is behind", e.ID, eventType, c.name)
		}
	}
}

func (s *Server) setState(k uint32, kind uint16, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.states[k]; ok && bytes.Equal(old.body, body) {
		return
	}
	s.version++
	s.states[k] = state{kind, body, s.version}
	for c := range s.conns {
		select {
		case c.wake <- struct{}{}:
		default:
		}
	}
}

func (s *Server) accept(l net.Listener) {
	for {
		nc, err := l.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.listener != l || len(s.conns) >= maxConns && !s.evict() {
			s.mu.Unlock()
			nc.Close()
			continue
		}
		c := &conn{s: s, nc: nc, name: nc.RemoteAddr().String(), key: s.key, wake: make(chan struct{}, 1), out: make(chan message, queued), done: make(chan struct{}), sent: map[uint32]uint64{}}
		s.conns[c] = false
		s.mu.Unlock()
		go c.serve()
	}
}

// evict ends a session that has not said hello yet, so that peers that
// connect and stay silent cannot keep Home Assistant out.
func (s *Server) evict() bool {
	for c, hello := range s.conns {
		if !hello {
			c.close()
			delete(s.conns, c)
			return true
		}
	}
	return false
}

// refused logs a refused session, at most once a minute, so that a peer
// that keeps trying does not fill the log.
func (s *Server) refused(format string, args ...any) {
	s.mu.Lock()
	now := time.Now()
	quiet := now.Sub(s.lastRefusal) < refusalLogEvery
	if !quiet {
		s.lastRefusal = now
	}
	s.mu.Unlock()
	if !quiet {
		log.Printf("esphome: "+format, args...)
	}
}

func (s *Server) debugf(format string, args ...any) {
	if s.Debugf != nil {
		s.Debugf(format, args...)
	}
}

// conn is one client session. Its reader runs in serve; a second goroutine
// writes state changes and events while the client is subscribed.
type conn struct {
	s    *Server
	nc   net.Conn
	name string
	key  []byte
	wake chan struct{}
	out  chan message
	done chan struct{}
	once sync.Once

	// subscribed and asked are guarded by s.mu, sent by pushStates.
	subscribed bool
	asked      bool
	sent       map[uint32]uint64

	// offers are the wake words Home Assistant offered in its last
	// configuration request; only the session's reader uses them.
	offers []ExternalWakeWord

	wmu sync.Mutex
	t   transport
}

func (c *conn) close() {
	c.once.Do(func() {
		close(c.done)
		c.nc.Close()
	})
}

func (c *conn) serve() {
	defer func() {
		c.close()
		c.s.mu.Lock()
		hello := c.s.conns[c]
		delete(c.s.conns, c)
		c.s.forget(c)
		voice := c.s.voiceConn == c
		if voice {
			c.s.voiceConn = nil
		}
		c.s.mu.Unlock()
		if hello {
			log.Printf("esphome: %s disconnected", c.name)
		}
		if voice {
			c.s.voice(VoiceSubscribed{false})
		}
	}()
	c.nc.SetDeadline(time.Now().Add(handshakeTimeout))
	c.t = transport{r: bufio.NewReader(c.nc), w: c.nc}
	first, err := c.t.r.Peek(1)
	if err != nil {
		return
	}
	c.s.mu.Lock()
	device := c.s.device
	c.s.mu.Unlock()
	switch {
	case first[0] == noiseIndicator:
		psk := c.key
		if psk == nil {
			psk = make([]byte, 32)
		}
		if err := c.t.handshake(psk, device.Name, strings.ToLower(strings.ReplaceAll(device.MAC, ":", ""))); err != nil {
			if errors.Is(err, errRejected) {
				c.s.refused("Noise handshake from %s refused: %v", c.name, err)
			}
			return
		}
	case first[0] == plaintextIndicator && c.key == nil:
	case first[0] == plaintextIndicator:
		c.t.reject("Bad indicator byte")
		c.s.refused("plaintext session from %s refused: the clock is paired, so it takes only Noise with its key", c.name)
		return
	default:
		return
	}
	go c.pushStates()
	for {
		c.s.mu.Lock()
		if c.s.conns[c] {
			c.nc.SetReadDeadline(time.Now().Add(idleTimeout))
		}
		c.s.mu.Unlock()
		kind, body, err := c.t.readMessage()
		if err != nil {
			return
		}
		if !c.handle(kind, body) {
			return
		}
	}
}

// handle answers one message and reports whether the session goes on.
// Before the hello only a ping or a disconnect is taken.
func (c *conn) handle(kind uint16, body []byte) bool {
	c.s.mu.Lock()
	hello := c.s.conns[c]
	device := c.s.device
	c.s.mu.Unlock()
	if !hello && kind != typeHelloRequest && kind != typePingRequest && kind != typeDisconnectRequest {
		return false
	}
	switch kind {
	case typeHelloRequest:
		fields, err := decode(body)
		if err != nil {
			return false
		}
		name := c.nc.RemoteAddr().String()
		for _, f := range fields {
			if f.num == 1 && f.wire == wireBytes {
				name = printable(f.bytes) + " at " + name
			}
		}
		c.s.mu.Lock()
		_, open := c.s.conns[c]
		if open {
			c.s.conns[c] = true
			c.name = name
		}
		c.s.mu.Unlock()
		if !open {
			return false
		}
		how := "plaintext"
		if c.t.encrypted() && c.key == nil {
			how = "Noise with the zero key, for pairing"
		} else if c.t.encrypted() {
			how = "Noise"
		}
		log.Printf("esphome: %s connected (%s)", c.name, how)
		return c.write(typeHelloResponse, helloResponse(device.Name, device.Version))
	case typeDisconnectRequest:
		c.write(typeDisconnectResponse, nil)
		return false
	case typeDisconnectResponse:
		return false
	case typePingRequest:
		return c.write(typePingResponse, nil)
	case typePingResponse:
		return true
	case typeDeviceInfoRequest:
		return c.write(typeDeviceInfoResponse, deviceInfo(device, c.key == nil, c.s.Voice != nil))
	case typeListEntitiesRequest:
		c.s.mu.Lock()
		entities := c.s.entities
		c.s.mu.Unlock()
		for _, e := range entities {
			if !c.write(e.listEntities(key(e))) {
				return false
			}
		}
		return c.write(typeListEntitiesDone, nil)
	case typeSubscribeStatesRequest:
		c.s.mu.Lock()
		c.subscribed = true
		c.s.mu.Unlock()
		select {
		case c.wake <- struct{}{}:
		default:
		}
		return true
	case typeSetNoiseKeyRequest:
		return c.setKey(body)
	case typeSubscribeHomeAssistantStates:
		return c.subscribe()
	case typeHomeAssistantState:
		return c.homeAssistantState(body)
	case typeSubscribeVoiceAssistant, typeVoiceAssistantResponse, typeVoiceAssistantEvent, typeVoiceAssistantAnnounce,
		typeVoiceAssistantConfigReq, typeVoiceAssistantSetConfig:
		return c.handleVoice(kind, body)
	case typeLightCommand, typeSwitchCommand, typeNumberCommand, typeSelectCommand, typeTimeCommand, typeMediaPlayerCommand:
		return c.command(kind, body)
	}
	c.s.debugf("esphome: message type %d from %s ignored", kind, c.name)
	return true
}

// setKey takes the key only over a zero-key Noise session while the server
// pairs, so the key never crosses the network in plaintext. After the reply
// every session ends and the server takes only the new key.
func (c *conn) setKey(body []byte) bool {
	fields, err := decode(body)
	if err != nil {
		return false
	}
	var psk []byte
	for _, f := range fields {
		if f.num == 1 && f.wire == wireBytes {
			psk, err = base64.StdEncoding.DecodeString(string(f.bytes))
		}
	}
	c.s.mu.Lock()
	pairing := c.s.key == nil && c.s.listener != nil
	c.s.mu.Unlock()
	switch {
	case !c.t.encrypted() || c.key != nil || !pairing:
		err = errors.New("only taken over Noise with the zero key while pairing")
	case err != nil || len(psk) != 32:
		err = errors.New("not 32 bytes in base64")
	case bytes.Equal(psk, make([]byte, 32)):
		err = errors.New("the zero key")
	case c.s.OnKey != nil:
		err = c.s.OnKey(psk)
	}
	if err != nil {
		log.Printf("esphome: key from %s refused: %v", c.name, err)
		return c.write(typeSetNoiseKeyResponse, boolMessage(false))
	}
	log.Printf("esphome: key set by %s; from now on only Noise with this key", c.name)
	ok := c.write(typeSetNoiseKeyResponse, boolMessage(true))
	c.s.mu.Lock()
	opened := c.s.opened
	c.s.mu.Unlock()
	time.AfterFunc(rekeyDelay, func() {
		c.s.mu.Lock()
		defer c.s.mu.Unlock()
		if c.s.listener == nil || c.s.opened != opened {
			return
		}
		c.s.disconnectAll()
		c.s.key = psk
	})
	return ok
}

// disconnectAll asks every client to disconnect and ends the sessions.
func (s *Server) disconnectAll() {
	for c := range s.conns {
		go func() {
			c.write(typeDisconnectRequest, nil)
			c.close()
		}()
	}
}

// command passes a command to its entity, only in a session encrypted with
// the key: not over plaintext and not with the zero key while pairing.
func (c *conn) command(kind uint16, body []byte) bool {
	fields, err := decode(body)
	if err != nil {
		return false
	}
	f := fieldMap(fields)
	k := uint32(f[1].value)
	c.s.mu.Lock()
	var target control
	for _, e := range c.s.entities {
		if ctl, ok := e.(control); ok && key(e) == k && ctl.commandType() == kind {
			target = ctl
		}
	}
	c.s.mu.Unlock()
	switch {
	case c.key == nil:
		c.s.refused("command from %s refused: only taken in a session encrypted with the key", c.name)
	case target == nil:
		c.s.debugf("esphome: command %d for unknown entity %08x from %s ignored", kind, k, c.name)
	default:
		target.command(f)
	}
	return true
}

// printable keeps a client's name to 64 printable characters, for the log
// and the web UI.
func printable(b []byte) string { return clean(b, 64) }

func (c *conn) write(kind uint16, body []byte) bool {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.nc.SetWriteDeadline(time.Now().Add(writeTimeout))
	return c.t.writeMessage(kind, body) == nil
}

// pushStates sends every state the client has not seen yet, whenever a
// state changes or the client subscribes, and the events and voice
// messages. A state set before
// an event was fired is sent before that event. It also pings the client,
// because aioesphomeapi does not ping while it receives states, and the
// session ends after idleTimeout without a message from the client.
func (c *conn) pushStates() {
	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	for {
		ok := true
		select {
		case <-c.done:
			return
		case <-ping.C:
			ok = c.write(typePingRequest, nil)
		case m := <-c.out:
			ok = c.writeStates() && c.write(m.kind, m.body)
		case <-c.wake:
			ok = c.writeStates()
		}
		if !ok {
			c.close()
			return
		}
	}
}

func (c *conn) writeStates() bool {
	c.s.mu.Lock()
	var pending []state
	for k, st := range c.s.states {
		if c.subscribed && st.version > c.sent[k] {
			pending = append(pending, st)
			c.sent[k] = st.version
		}
	}
	c.s.mu.Unlock()
	for _, st := range pending {
		if !c.write(st.kind, st.body) {
			return false
		}
	}
	return true
}
