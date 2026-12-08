package esphome

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"math"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/flynn/noise"
)

var (
	testDevice = Device{Name: "luna", MAC: "AA:BB:CC:00:11:22", Version: "2026-12-08", Model: "Smart Clock Essential", Manufacturer: "Lenovo", WebPort: 80}
	testLight  = &Sensor{ID: "illuminance", Name: "Illuminance", Unit: "lx", DeviceClass: "illuminance", Decimals: 1, StateClass: StateClassMeasurement}
)

func TestProtobuf(t *testing.T) {
	var e encoder
	e.uint(1, 300)
	e.bool(2, true)
	e.bool(3, false)
	e.string(4, "luna")
	e.string(5, "")
	e.fixed32(6, 0xdeadbeef)
	e.float(7, 1.5)
	minusOne := int32(-1)
	e.uint(8, uint64(int64(minusOne)))
	want := []byte{0x08, 0xac, 0x02, 0x10, 0x01, 0x22, 4, 'l', 'u', 'n', 'a', 0x35, 0xef, 0xbe, 0xad, 0xde, 0x3d, 0, 0, 0xc0, 0x3f,
		0x40, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01}
	if !bytes.Equal(e, want) {
		t.Fatalf("% x\nwant % x", []byte(e), want)
	}
	fields, err := decode(e)
	if err != nil || len(fields) != 6 {
		t.Fatal(fields, err)
	}
	if f := fields[0]; f.num != 1 || f.value != 300 {
		t.Errorf("%+v", f)
	}
	if f := fields[2]; f.num != 4 || string(f.bytes) != "luna" {
		t.Errorf("%+v", f)
	}
	if f := fields[4]; f.num != 7 || math.Float32frombits(uint32(f.value)) != 1.5 {
		t.Errorf("%+v", f)
	}
	fixed64 := binary.LittleEndian.AppendUint64([]byte{0x09}, 7)
	if fields, err := decode(fixed64); err != nil || fields[0].value != 7 {
		t.Errorf("fixed64: %v %v", fields, err)
	}
	for _, bad := range [][]byte{{0x08}, {0x22, 5, 'a'}, {0x35, 1, 2}, {0x0b}, {0x00, 0x01}, {0x22, 0xff, 0xff, 0xff, 0xff, 0x0f}} {
		if _, err := decode(bad); err == nil {
			t.Errorf("% x decoded", bad)
		}
	}
}

func startServer(t *testing.T, key []byte) (*Server, string, chan []byte) {
	t.Helper()
	s := New(testDevice, testLight)
	keys := make(chan []byte, 1)
	s.OnKey = func(key []byte) error {
		keys <- key
		return nil
	}
	if err := s.Listen("127.0.0.1:0", key); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, s.listener.Addr().String(), keys
}

// client is the other side, as aioesphomeapi does it.
type client struct {
	t      *testing.T
	nc     net.Conn
	tr     transport
	server string
}

func dial(t *testing.T, addr string) *client {
	t.Helper()
	nc, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { nc.Close() })
	nc.SetDeadline(time.Now().Add(5 * time.Second))
	return &client{t: t, nc: nc, tr: transport{r: bufio.NewReader(nc), w: nc}}
}

// handshake sends the client hello and the first handshake message in one
// write, as aioesphomeapi does, and returns the server's rejection, if any.
func (c *client) handshake(psk []byte) string {
	c.t.Helper()
	hs, err := noise.NewHandshakeState(noise.Config{CipherSuite: cipherSuite, Pattern: noise.HandshakeNN, Initiator: true, Prologue: []byte("NoiseAPIInit\x00\x00"), PresharedKey: psk})
	if err != nil {
		c.t.Fatal(err)
	}
	msg, _, _, err := hs.WriteMessage([]byte{handshakeOK}, nil)
	if err != nil {
		c.t.Fatal(err)
	}
	out := append([]byte{noiseIndicator, 0, 0, noiseIndicator, byte(len(msg) >> 8), byte(len(msg))}, msg...)
	if _, err := c.nc.Write(out); err != nil {
		c.t.Fatal(err)
	}
	hello, err := c.tr.readNoiseFrame(1000)
	if err != nil {
		c.t.Fatal(err)
	}
	c.server = string(hello)
	reply, err := c.tr.readNoiseFrame(1000)
	if err != nil {
		c.t.Fatal(err)
	}
	if reply[0] != handshakeOK {
		return string(reply[1:])
	}
	_, send, recv, err := hs.ReadMessage(nil, reply[1:])
	if err != nil {
		c.t.Fatal(err)
	}
	c.tr.send, c.tr.recv = send, recv
	return ""
}

func (c *client) send(kind uint16, body []byte) {
	c.t.Helper()
	if err := c.tr.writeMessage(kind, body); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) receive() (uint16, map[int]field) {
	c.t.Helper()
	kind, body, err := c.tr.readMessage()
	if err != nil {
		c.t.Fatal(err)
	}
	fields, err := decode(body)
	if err != nil {
		c.t.Fatal(err)
	}
	m := map[int]field{}
	for _, f := range fields {
		m[f.num] = f
	}
	return kind, m
}

func (c *client) expect(kind uint16) map[int]field {
	c.t.Helper()
	got, fields := c.receive()
	if got != kind {
		c.t.Fatalf("message type %d, want %d", got, kind)
	}
	return fields
}

func (c *client) hello() {
	c.t.Helper()
	var e encoder
	e.string(1, "Home Assistant 2026.12.1")
	e.uint(2, 1)
	e.uint(3, 19)
	c.send(typeHelloRequest, e)
	f := c.expect(typeHelloResponse)
	if f[1].value != 1 || f[2].value != 10 || string(f[4].bytes) != "luna" || string(f[3].bytes) != "clockd 2026-12-08" {
		c.t.Errorf("hello response %+v", f)
	}
}

func (c *client) closed() bool {
	c.nc.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, err := c.tr.r.ReadByte()
	return err != nil
}

func setKeyRequest(key []byte) []byte {
	var e encoder
	e.string(1, base64.StdEncoding.EncodeToString(key))
	return e
}

func TestPlaintextSession(t *testing.T) {
	s, addr, _ := startServer(t, nil)
	c := dial(t, addr)
	c.send(typeDeviceInfoRequest, nil)
	if !c.closed() {
		t.Error("a request before the hello was answered")
	}

	c = dial(t, addr)
	c.send(typePingRequest, nil)
	c.expect(typePingResponse)
	c.hello()
	if clients := s.Clients(); len(clients) != 1 || !strings.HasPrefix(clients[0], "Home Assistant 2026.12.1 at 127.0.0.1:") {
		t.Errorf("clients %q", clients)
	}
	c.send(typeDeviceInfoRequest, nil)
	f := c.expect(typeDeviceInfoResponse)
	if string(f[2].bytes) != "luna" || string(f[3].bytes) != "AA:BB:CC:00:11:22" || string(f[4].bytes) != "2026-12-08" ||
		string(f[6].bytes) != "Smart Clock Essential" || string(f[12].bytes) != "Lenovo" || f[10].value != 80 ||
		f[19].value != 1 || f[26].value != 1 {
		t.Errorf("device info %+v", f)
	}

	c.send(typeListEntitiesRequest, nil)
	f = c.expect(typeListEntitiesSensor)
	k := uint32(f[2].value)
	if string(f[1].bytes) != "illuminance" || string(f[3].bytes) != "Illuminance" || string(f[6].bytes) != "lx" || f[7].value != 1 ||
		string(f[9].bytes) != "illuminance" || f[10].value != 1 || k != key(testLight) {
		t.Errorf("sensor %+v", f)
	}
	c.expect(typeListEntitiesDone)

	s.SetSensor(testLight, 12.5)
	c.send(typeSubscribeStatesRequest, nil)
	f = c.expect(typeSensorState)
	if uint32(f[1].value) != k || math.Float32frombits(uint32(f[2].value)) != 12.5 {
		t.Errorf("state %+v", f)
	}
	s.SetSensor(testLight, 12.5)
	s.SetSensor(testLight, 3)
	f = c.expect(typeSensorState)
	if math.Float32frombits(uint32(f[2].value)) != 3 {
		t.Errorf("state %+v, want the change to 3 and not the same value again", f)
	}

	c.send(999, []byte{1, 2, 3})
	c.send(typePingRequest, nil)
	c.expect(typePingResponse)

	c.send(typeSetNoiseKeyRequest, setKeyRequest(bytes.Repeat([]byte{7}, 32)))
	if f := c.expect(typeSetNoiseKeyResponse); f[1].value != 0 {
		t.Error("a key sent in plaintext was taken")
	}

	c.send(typeDisconnectRequest, nil)
	c.expect(typeDisconnectResponse)
	if !c.closed() {
		t.Error("the session stayed open after the disconnect")
	}
}

func TestPairing(t *testing.T) {
	s, addr, keys := startServer(t, nil)
	zero := make([]byte, 32)
	waiting := dial(t, addr)
	waiting.hello()

	c := dial(t, addr)
	if reason := c.handshake(zero); reason != "" {
		t.Fatal(reason)
	}
	if c.server != "\x01luna\x00aabbcc001122\x00" {
		t.Errorf("server hello %q", c.server)
	}
	c.hello()
	c.send(typeDeviceInfoRequest, nil)
	if f := c.expect(typeDeviceInfoResponse); f[26].value != 1 {
		t.Error("not provisionable while pairing")
	}
	for _, bad := range [][]byte{zero, {1, 2, 3}} {
		c.send(typeSetNoiseKeyRequest, setKeyRequest(bad))
		if f := c.expect(typeSetNoiseKeyResponse); f[1].value != 0 {
			t.Errorf("key % x taken", bad)
		}
	}
	key := bytes.Repeat([]byte{7}, 32)
	c.send(typeSetNoiseKeyRequest, setKeyRequest(key))
	if f := c.expect(typeSetNoiseKeyResponse); f[1].value != 1 {
		t.Fatal("the key was refused")
	}
	if got := <-keys; !bytes.Equal(got, key) {
		t.Errorf("OnKey got % x", got)
	}
	c.expect(typeDisconnectRequest)
	waiting.expect(typeDisconnectRequest)
	if !c.closed() || !waiting.closed() {
		t.Error("the sessions stayed open after the key was set")
	}

	plain := dial(t, addr)
	plain.send(typeHelloRequest, nil)
	if frame, err := plain.tr.readNoiseFrame(100); err != nil || string(frame) != "\x01Bad indicator byte" || !plain.closed() {
		t.Errorf("plaintext once paired: %q %v", frame, err)
	}
	if reason := dial(t, addr).handshake(zero); reason != macFailure {
		t.Errorf("the zero key once paired: %q", reason)
	}

	c = dial(t, addr)
	if reason := c.handshake(key); reason != "" {
		t.Fatal(reason)
	}
	c.hello()
	c.send(typeDeviceInfoRequest, nil)
	if f := c.expect(typeDeviceInfoResponse); f[26].value != 0 || f[19].value != 1 {
		t.Errorf("device info once paired %+v", f)
	}
	c.send(typeSetNoiseKeyRequest, setKeyRequest(bytes.Repeat([]byte{8}, 32)))
	if f := c.expect(typeSetNoiseKeyResponse); f[1].value != 0 {
		t.Error("a paired session changed the key")
	}
	c.send(typeSubscribeStatesRequest, nil)
	s.SetSensor(testLight, 0.4)
	if f := c.expect(typeSensorState); math.Float32frombits(uint32(f[2].value)) != 0.4 {
		t.Errorf("state %+v", f)
	}
}

func TestStartPaired(t *testing.T) {
	key := bytes.Repeat([]byte{9}, 32)
	_, addr, _ := startServer(t, key)
	if reason := dial(t, addr).handshake(bytes.Repeat([]byte{1}, 32)); reason != macFailure {
		t.Errorf("a wrong key: %q", reason)
	}
	c := dial(t, addr)
	if reason := c.handshake(key); reason != "" {
		t.Fatal(reason)
	}
	c.hello()
}

func TestLimits(t *testing.T) {
	s, addr, _ := startServer(t, nil)

	c := dial(t, addr)
	frame := binary.AppendUvarint([]byte{plaintextIndicator}, maxMessage+1)
	c.nc.Write(append(frame, typeHelloRequest))
	if !c.closed() {
		t.Error("an oversized plaintext message was read")
	}
	c = dial(t, addr)
	c.nc.Write([]byte{noiseIndicator, 0xff, 0xff})
	if !c.closed() {
		t.Error("an oversized client hello was read")
	}
	c = dial(t, addr)
	c.nc.Write([]byte{0x42})
	if !c.closed() {
		t.Error("an unknown indicator was taken")
	}

	var open []*client
	for range maxConns {
		c := dial(t, addr)
		c.hello()
		open = append(open, c)
	}
	if !dial(t, addr).closed() {
		t.Error("a connection over the limit stayed open")
	}
	open[0].nc.Close()
	time.Sleep(100 * time.Millisecond)
	dial(t, addr).hello()

	s.Close()
	s.Listen(addr, nil)
	var silent []*client
	for range maxConns {
		silent = append(silent, dial(t, addr))
	}
	time.Sleep(100 * time.Millisecond)
	dial(t, addr).hello()
	if !silent[0].closed() && !silent[1].closed() && !silent[2].closed() && !silent[3].closed() {
		t.Error("silent connections kept a client out")
	}

	c = dial(t, addr)
	c.hello()
	s.Close()
	if !c.closed() {
		t.Error("Close left a session open")
	}
	if _, err := net.Dial("tcp", addr); err == nil {
		t.Error("the port is still open after Close")
	}
}

func TestHandshakeTimeout(t *testing.T) {
	old := handshakeTimeout
	handshakeTimeout = 200 * time.Millisecond
	t.Cleanup(func() { handshakeTimeout = old })
	_, addr, _ := startServer(t, nil)
	c := dial(t, addr)
	c.nc.Write([]byte{plaintextIndicator})
	start := time.Now()
	if !c.closed() || time.Since(start) > time.Second {
		t.Error("a silent client was not dropped")
	}
}

func TestKeyChangeEndsSessions(t *testing.T) {
	s, addr, _ := startServer(t, nil)
	c := dial(t, addr)
	c.hello()
	key := bytes.Repeat([]byte{3}, 32)
	if err := s.Listen(addr, key); err != nil {
		t.Fatal(err)
	}
	if !c.closed() {
		t.Error("the plaintext session outlived the key")
	}
	if slices.Contains(s.Clients(), "") {
		t.Error("an empty client name")
	}
}

func TestPrintable(t *testing.T) {
	if got := printable([]byte("HA\x1b[31m\n" + strings.Repeat("x", 80))); got != "HA[31m"+strings.Repeat("x", 58) {
		t.Errorf("%q", got)
	}
}

func TestPing(t *testing.T) {
	old := pingEvery
	pingEvery = 100 * time.Millisecond
	t.Cleanup(func() { pingEvery = old })
	s, addr, _ := startServer(t, nil)
	c := dial(t, addr)
	c.hello()
	c.expect(typePingRequest)
	c.send(typePingResponse, nil)
	c.expect(typePingRequest)
	c.nc.Close()
	for len(s.Clients()) > 0 {
		time.Sleep(10 * time.Millisecond)
	}
}

func TestEventsAndBinarySensors(t *testing.T) {
	button := &Event{ID: "play_button", Name: "Play button", DeviceClass: "button", Types: []string{"press", "hold"}}
	mute := &BinarySensor{ID: "mute", Name: "Mute switch"}
	s := New(testDevice, mute, button)
	if err := s.Listen("127.0.0.1:0", nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	addr := s.listener.Addr().String()

	s.Fire(button, "press")
	s.SetBinarySensor(mute, true)
	c := dial(t, addr)
	c.hello()
	c.send(typeListEntitiesRequest, nil)
	if f := c.expect(typeListEntitiesBinarySensor); string(f[1].bytes) != "mute" || uint32(f[2].value) != key(mute) {
		t.Errorf("binary sensor %+v", f)
	}
	if f := c.expect(typeListEntitiesEvent); string(f[1].bytes) != "play_button" || string(f[8].bytes) != "button" {
		t.Errorf("event %+v", f)
	}
	c.expect(typeListEntitiesDone)
	s.Fire(button, "hold")
	c.send(typeSubscribeStatesRequest, nil)
	if f := c.expect(typeBinarySensorState); uint32(f[1].value) != key(mute) || f[2].value != 1 {
		t.Errorf("state %+v", f)
	}

	s.Fire(button, "press")
	s.Fire(button, "press")
	s.SetBinarySensor(mute, false)
	var events int
	for range 3 {
		switch kind, f := c.receive(); {
		case kind == typeEvent && uint32(f[1].value) == key(button) && string(f[2].bytes) == "press":
			events++
		case kind != typeBinarySensorState || f[2].value != 0:
			t.Errorf("message %d %+v", kind, f)
		}
	}
	if events != 2 {
		t.Errorf("%d press events, want 2", events)
	}

	behind := dial(t, addr)
	behind.hello()
	behind.send(typeSubscribeStatesRequest, nil)
	behind.expect(typeBinarySensorState)
	start := time.Now()
	for range 100_000 {
		s.Fire(button, strings.Repeat("x", 1000))
	}
	if time.Since(start) > 5*time.Second {
		t.Error("Fire waited for a client that does not read")
	}
	c.send(typePingRequest, nil)
	for {
		if kind, _ := c.receive(); kind == typePingResponse {
			break
		}
	}
}

func TestCommandsOnlyWithTheKey(t *testing.T) {
	got := make(chan bool, 4)
	alarm := &Switch{ID: "alarm_1", Name: "Alarm 1", Set: func(on bool) { got <- on }}
	s := New(testDevice, testLight, alarm)
	if err := s.Listen("127.0.0.1:0", nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	addr := s.listener.Addr().String()
	var on encoder
	on.fixed32(1, key(alarm))
	on.bool(2, true)

	plain := dial(t, addr)
	plain.hello()
	plain.send(typeSwitchCommand, on)
	zero := dial(t, addr)
	if reason := zero.handshake(make([]byte, 32)); reason != "" {
		t.Fatal(reason)
	}
	zero.hello()
	zero.send(typeSwitchCommand, on)
	for _, c := range []*client{plain, zero} {
		c.send(typePingRequest, nil)
		c.expect(typePingResponse)
	}
	if len(got) != 0 {
		t.Error("a command was taken while pairing")
	}

	psk := bytes.Repeat([]byte{5}, 32)
	s.Listen(addr, psk)
	c := dial(t, addr)
	if reason := c.handshake(psk); reason != "" {
		t.Fatal(reason)
	}
	c.hello()
	c.send(typeSwitchCommand, on)
	var other encoder
	other.fixed32(1, key(testLight))
	other.bool(2, true)
	c.send(typeSwitchCommand, other)
	c.send(typeNumberCommand, on)
	c.send(typePingRequest, nil)
	c.expect(typePingResponse)
	if len(got) != 1 || !<-got {
		t.Error("the command was not taken once in the paired session")
	}
	c.send(typeSwitchCommand, []byte{0x0d, 1})
	if !c.closed() {
		t.Error("a malformed command was taken")
	}
}

func TestSetEntities(t *testing.T) {
	first := &Switch{ID: "alarm_1", Name: "Alarm 1"}
	second := &Switch{ID: "alarm_2", Name: "Alarm 2"}
	s := New(testDevice, first, second)
	if err := s.Listen("127.0.0.1:0", nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	addr := s.listener.Addr().String()
	s.SetSwitch(second, true)
	c := dial(t, addr)
	c.hello()
	s.SetEntities(first, second)
	c.send(typePingRequest, nil)
	c.expect(typePingResponse)

	s.SetEntities(first)
	c.expect(typeDisconnectRequest)
	if !c.closed() {
		t.Error("the session outlived the change of entities")
	}
	c = dial(t, addr)
	c.hello()
	c.send(typeListEntitiesRequest, nil)
	if f := c.expect(typeListEntitiesSwitch); string(f[1].bytes) != "alarm_1" {
		t.Errorf("%+v", f)
	}
	c.expect(typeListEntitiesDone)
	s.SetSwitch(first, false)
	c.send(typeSubscribeStatesRequest, nil)
	c.expect(typeSwitchState)
	c.send(typePingRequest, nil)
	if kind, f := c.receive(); kind != typePingResponse {
		t.Errorf("message %d %+v, want only the state of alarm_1", kind, f)
	}
}
