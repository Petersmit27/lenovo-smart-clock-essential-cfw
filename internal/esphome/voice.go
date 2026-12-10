package esphome

import (
	"context"
	"errors"
	"log"
	"net/netip"
	"slices"
	"strings"
	"time"
)

const (
	typeSubscribeVoiceAssistant    = 89
	typeVoiceAssistantRequest      = 90
	typeVoiceAssistantResponse     = 91
	typeVoiceAssistantEvent        = 92
	typeVoiceAssistantAudio        = 106
	typeVoiceAssistantAnnounce     = 119
	typeVoiceAssistantAnnounceDone = 120
	typeVoiceAssistantConfigReq    = 121
	typeVoiceAssistantConfigResp   = 122
	typeVoiceAssistantSetConfig    = 123
)

// voiceFeatures are the voice assistant, microphone audio over the API
// connection, announcements and start conversation, as a Voice PE with a
// media player and no speaker sends them. Without the speaker flag Home
// Assistant sends replies as URLs for the media player.
const voiceFeatures = 1 | 4 | 16 | 32

// fetchTime is how long the downloads of one set configuration may take:
// Home Assistant asks for the configuration right after it and waits 5 s
// for the answer.
const fetchTime = 3 * time.Second

// The event types of VoiceEvent.
const (
	VoiceError          = 0
	VoiceRunStart       = 1
	VoiceRunEnd         = 2
	VoiceSTTStart       = 3
	VoiceSTTEnd         = 4
	VoiceIntentStart    = 5
	VoiceIntentEnd      = 6
	VoiceTTSStart       = 7
	VoiceTTSEnd         = 8
	VoiceSTTVADStart    = 11
	VoiceSTTVADEnd      = 12
	VoiceIntentProgress = 100
)

// VoiceMessage is what Home Assistant sends the voice assistant:
// VoiceSubscribed, VoiceStarted, VoiceEvent, VoiceAnnounce or
// VoiceWakeWords.
type VoiceMessage interface{ voiceMessage() }

// VoiceSubscribed: Home Assistant subscribed to the voice assistant, or
// the session that had subscribed ended or unsubscribed.
type VoiceSubscribed struct{ On bool }

// VoiceStarted answers a start request: Error when Home Assistant could not
// start a run.
type VoiceStarted struct{ Error bool }

// VoiceEvent is a step of a run, with its data such as text or url.
type VoiceEvent struct {
	Type int
	Data map[string]string
}

// VoiceAnnounce asks to play Preannounce, if set, and then URL, and to
// start a conversation after them when StartConversation is set.
type VoiceAnnounce struct {
	URL               string
	Preannounce       string
	Text              string
	StartConversation bool
}

// VoiceWakeWords: Home Assistant set the active wake words, already
// limited to the available ones and to Max. The session answers the next
// configuration request once Done is closed, or after a second.
type VoiceWakeWords struct {
	Active []string
	Done   chan struct{}
}

func (VoiceSubscribed) voiceMessage() {}
func (VoiceWakeWords) voiceMessage()  {}
func (VoiceStarted) voiceMessage()    {}
func (VoiceEvent) voiceMessage()      {}
func (VoiceAnnounce) voiceMessage()   {}

// WakeWord is a wake word the clock can listen for.
type WakeWord struct {
	ID        string
	Phrase    string
	Languages []string
}

// ExternalWakeWord is a model that Home Assistant offers for download: a
// manifest at URL, and its model of Size bytes with the SHA-256 Hash.
type ExternalWakeWord struct {
	WakeWord
	Type string
	Size int64
	Hash string
	URL  string
}

// VoiceConfig is the wake words Home Assistant offers in its wake word
// selects, the active ones, and how many may be active.
type VoiceConfig struct {
	Available []WakeWord
	Active    []string
	Max       int
}

// SetVoiceConfig sets what the clock answers Home Assistant's configuration
// request with.
func (s *Server) SetVoiceConfig(c VoiceConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.voiceConfig = c
}

// VoiceStart asks Home Assistant to start a run, and reports whether a
// session is subscribed to the voice assistant. wakeWord is the phrase that
// started it, empty for none; Home Assistant picks the pipeline whose wake
// word select shows it.
func (s *Server) VoiceStart(wakeWord string) bool {
	var e encoder
	e.bool(1, true)
	e.uint(3, 1)
	var settings encoder
	settings.float(3, 1)
	e.string(4, string(settings))
	e.string(5, wakeWord)
	return s.sendVoice(typeVoiceAssistantRequest, e)
}

// VoiceStop aborts the run.
func (s *Server) VoiceStop() bool {
	return s.sendVoice(typeVoiceAssistantRequest, nil)
}

// VoiceAudio sends microphone audio: 16-bit mono samples at 16 kHz, little
// endian.
func (s *Server) VoiceAudio(data []byte) bool {
	var e encoder
	e.string(1, string(data))
	return s.sendVoice(typeVoiceAssistantAudio, e)
}

// VoiceAudioEnd tells Home Assistant that the run's audio has ended.
func (s *Server) VoiceAudioEnd() bool {
	var e encoder
	e.bool(2, true)
	return s.sendVoice(typeVoiceAssistantAudio, e)
}

// VoiceAnnounceFinished tells Home Assistant that an announcement or a
// reply has ended.
func (s *Server) VoiceAnnounceFinished(ok bool) bool {
	return s.sendVoice(typeVoiceAssistantAnnounceDone, boolMessage(ok))
}

// sendVoice queues a message for the subscribed session; it never waits
// for the network.
func (s *Server) sendVoice(kind uint16, body []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.voiceConn
	if c == nil {
		return false
	}
	select {
	case c.out <- message{kind, body}:
		return true
	default:
		s.debugf("esphome: voice message %d for %s dropped, the client is behind", kind, c.name)
		return false
	}
}

func (s *Server) voice(m VoiceMessage) {
	if s.Voice != nil {
		s.Voice(m)
	}
}

// handleVoice takes the voice assistant's messages, only in a session
// encrypted with the key, and the steps of a run only from the session
// that subscribed.
func (c *conn) handleVoice(kind uint16, body []byte) bool {
	fields, err := decode(body)
	if err != nil {
		return false
	}
	f := fieldMap(fields)
	if c.key == nil {
		c.s.debugf("esphome: voice assistant message %d from %s ignored: only taken with the key", kind, c.name)
		return true
	}
	c.s.mu.Lock()
	subscribed := c.s.voiceConn == c
	config := c.s.voiceConfig
	c.s.mu.Unlock()
	switch {
	case kind == typeSubscribeVoiceAssistant:
		c.subscribeVoice(f[1].value != 0)
	case kind == typeVoiceAssistantConfigReq:
		c.offers = externalWakeWords(fields)
		return c.write(typeVoiceAssistantConfigResp, configResponse(config, c.offers))
	case kind == typeVoiceAssistantSetConfig:
		c.setVoiceConfig(fields)
	case !subscribed:
		c.s.debugf("esphome: voice assistant message %d from %s ignored: not subscribed", kind, c.name)
	case kind == typeVoiceAssistantResponse:
		c.s.voice(VoiceStarted{Error: f[2].value != 0})
	case kind == typeVoiceAssistantEvent:
		c.s.voice(voiceEvent(fields))
	case kind == typeVoiceAssistantAnnounce:
		c.s.voice(VoiceAnnounce{URL: string(f[1].bytes), Text: clean(f[2].bytes, maxStateLen), Preannounce: string(f[3].bytes), StartConversation: f[4].value != 0})
	}
	return true
}

func voiceEvent(fields []field) VoiceEvent {
	e := VoiceEvent{Data: map[string]string{}}
	for _, f := range fields {
		switch {
		case f.num == 1 && f.wire == wireVarint:
			e.Type = int(f.value)
		case f.num == 2 && f.wire == wireBytes:
			sub, err := decode(f.bytes)
			if err != nil {
				continue
			}
			d := fieldMap(sub)
			e.Data[string(d[1].bytes)] = string(d[2].bytes)
		}
	}
	return e
}

// subscribeVoice makes this session the one that runs the voice assistant.
// Only one session can: a newer one takes over, because the older one is
// most likely a session Home Assistant has given up on.
func (c *conn) subscribeVoice(on bool) {
	c.s.mu.Lock()
	old := c.s.voiceConn
	switch {
	case on:
		c.s.voiceConn = c
	case old == c:
		c.s.voiceConn = nil
	}
	changed := old != c.s.voiceConn
	c.s.mu.Unlock()
	if !changed {
		return
	}
	if old != nil {
		c.s.voice(VoiceSubscribed{false})
	}
	if on {
		log.Printf("esphome: %s subscribed to the voice assistant", c.name)
		c.s.voice(VoiceSubscribed{true})
	}
}

// setVoiceConfig keeps the active wake words the clock has, at most Max,
// and waits until the clock has taken them: Home Assistant asks for the
// configuration right after it. A wake word that the session offered goes
// through FetchWakeWord also when the clock lists it, because the files
// can have gone since the list was made.
func (c *conn) setVoiceConfig(fields []field) {
	c.s.mu.Lock()
	config := c.s.voiceConfig
	c.s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), fetchTime)
	defer cancel()
	var active []string
	for _, f := range fields {
		id := string(f.bytes)
		if f.num != 1 || f.wire != wireBytes || len(active) == config.Max || slices.Contains(active, id) {
			continue
		}
		if i := slices.IndexFunc(c.offers, func(w ExternalWakeWord) bool { return w.ID == id && w.Type == "micro" }); i >= 0 {
			if err := c.fetch(ctx, c.offers[i]); err != nil {
				log.Printf("esphome: wake word %s from Home Assistant: %v", id, err)
				continue
			}
		} else if !slices.ContainsFunc(config.Available, func(w WakeWord) bool { return w.ID == id }) {
			continue
		}
		active = append(active, id)
	}
	c.s.mu.Lock()
	c.s.voiceConfig.Active = active
	c.s.mu.Unlock()
	c.s.debugf("esphome: active wake words %q", active)
	if c.s.Voice == nil {
		return
	}
	done := make(chan struct{})
	c.s.voice(VoiceWakeWords{active, done})
	select {
	case <-done:
	case <-time.After(time.Second):
	}
}

func (c *conn) fetch(ctx context.Context, w ExternalWakeWord) error {
	if c.s.FetchWakeWord == nil {
		return errors.New("the clock does not download wake words")
	}
	peer, err := netip.ParseAddrPort(c.nc.RemoteAddr().String())
	if err != nil {
		return err
	}
	return c.s.FetchWakeWord(ctx, w, peer.Addr().Unmap())
}

func externalWakeWords(fields []field) []ExternalWakeWord {
	var offers []ExternalWakeWord
	for _, f := range fields {
		if f.num != 1 || f.wire != wireBytes {
			continue
		}
		sub, err := decode(f.bytes)
		if err != nil {
			continue
		}
		var w ExternalWakeWord
		for _, g := range sub {
			switch g.num {
			case 1:
				w.ID = string(g.bytes)
			case 2:
				w.Phrase = clean(g.bytes, maxStateLen)
			case 3:
				w.Languages = append(w.Languages, clean(g.bytes, maxStateLen))
			case 4:
				w.Type = string(g.bytes)
			case 5:
				w.Size = int64(g.value)
			case 6:
				w.Hash = string(g.bytes)
			case 7:
				w.URL = string(g.bytes)
			}
		}
		offers = append(offers, w)
	}
	return offers
}

// offered are the offers that the configuration lists next to the
// installed wake words: microWakeWord models whose id and phrase no other
// wake word has. Home Assistant's selects show the phrases.
func offered(installed []WakeWord, offers []ExternalWakeWord) []ExternalWakeWord {
	var listed []ExternalWakeWord
	taken := func(w WakeWord) bool {
		same := func(o WakeWord) bool { return o.ID == w.ID || strings.EqualFold(o.Phrase, w.Phrase) }
		return slices.ContainsFunc(installed, same) || slices.ContainsFunc(listed, func(o ExternalWakeWord) bool { return same(o.WakeWord) })
	}
	for _, w := range offers {
		if w.Type == "micro" && w.ID != "" && w.Phrase != "" && !taken(w.WakeWord) {
			listed = append(listed, w)
		}
	}
	return listed
}

func configResponse(c VoiceConfig, offers []ExternalWakeWord) []byte {
	available := slices.Clone(c.Available)
	for _, w := range offered(c.Available, offers) {
		available = append(available, w.WakeWord)
	}
	var e encoder
	for _, w := range available {
		var sub encoder
		sub.string(1, w.ID)
		sub.string(2, w.Phrase)
		for _, l := range w.Languages {
			sub.string(3, l)
		}
		e.string(1, string(sub))
	}
	for _, id := range c.Active {
		e.string(2, id)
	}
	e.uint(3, uint64(c.Max))
	return e
}
