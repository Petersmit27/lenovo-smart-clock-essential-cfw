package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"smart-clock-cfw/internal/buttons"
	"smart-clock-cfw/internal/esphome"
	"smart-clock-cfw/internal/leds"
	"smart-clock-cfw/internal/settings"
)

// fakeVoice stands in for Home Assistant's session, the media player, the
// LEDs and the microphones, and records what the satellite does to them.
type fakeVoice struct {
	calls   []string
	link    bool
	dones   map[int]func(bool)
	lastID  int
	holding bool
	open    bool
	mode    feedMode
	settled bool
}

func (f *fakeVoice) VoiceStart(wakeWord string) bool {
	f.calls = append(f.calls, "start "+wakeWord)
	return f.link
}

func (f *fakeVoice) VoiceStop() bool {
	f.calls = append(f.calls, "stop")
	return f.link
}

func (f *fakeVoice) VoiceAnnounceFinished(ok bool) bool {
	f.calls = append(f.calls, fmt.Sprint("finished ", ok))
	return f.link
}

func (f *fakeVoice) announce(url string, done func(bool)) int {
	f.calls = append(f.calls, "play "+url)
	f.lastID++
	f.dones[f.lastID] = done
	return f.lastID
}

func (f *fakeVoice) cancel(id int) {
	if f.dones[id] != nil {
		f.calls = append(f.calls, "cancel")
		delete(f.dones, id)
	}
}

func (f *fakeVoice) converse(on bool) { f.holding = on }

func (f *fakeVoice) Show(p leds.Pattern) { f.calls = append(f.calls, "leds "+p.String()) }

func (f *fakeVoice) setOpen(on bool)    { f.open = on }
func (f *fakeVoice) setMode(m feedMode) { f.mode = m }
func (f *fakeVoice) ready() bool        { return f.settled }

// played ends the announcement that plays, as the media player does.
func (f *fakeVoice) played(t *testing.T, ok bool) {
	t.Helper()
	done := f.dones[f.lastID]
	if done == nil {
		t.Fatal("nothing plays")
	}
	delete(f.dones, f.lastID)
	done(ok)
}

func (f *fakeVoice) took(t *testing.T, want ...string) {
	t.Helper()
	if !slices.Equal(f.calls, want) {
		t.Errorf("\n got %s\nwant %s", strings.Join(f.calls, ", "), strings.Join(want, ", "))
	}
	f.calls = nil
}

var t0 = time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)

func newTestSatellite() (*satellite, *fakeVoice) {
	f := &fakeVoice{link: true, dones: map[int]func(bool){}, settled: true}
	s := newSatellite(f, f, f, f)
	s.message(esphome.VoiceSubscribed{On: true}, t0)
	return s, f
}

func event(kind int, data ...string) esphome.VoiceEvent {
	e := esphome.VoiceEvent{Type: kind, Data: map[string]string{}}
	for i := 0; i+1 < len(data); i += 2 {
		e.Data[data[i]] = data[i+1]
	}
	return e
}

// listening starts a run and lets Home Assistant start it.
func listening(t *testing.T, s *satellite, f *fakeVoice) {
	t.Helper()
	s.start("", t0)
	s.message(esphome.VoiceStarted{}, t0)
	s.message(event(esphome.VoiceRunStart, "url", "http://ha/stream.flac"), t0)
	s.message(event(esphome.VoiceSTTStart), t0)
	if s.state != satListening || f.mode != feedMic || !f.holding {
		t.Fatalf("state %s, mode %d, media held %t", s.state, f.mode, f.holding)
	}
	f.took(t, "start ", "leds steady")
}

func TestSatelliteConversation(t *testing.T) {
	s, f := newTestSatellite()
	if !f.open {
		t.Error("the microphones are not opened for Home Assistant")
	}
	listening(t, s, f)
	s.message(event(esphome.VoiceSTTVADEnd), t0)
	if s.state != satThinking || f.mode != feedOff {
		t.Errorf("after the speech: %s, mode %d", s.state, f.mode)
	}
	s.message(event(esphome.VoiceSTTEnd, "text", "what time is it"), t0)
	s.message(event(esphome.VoiceIntentEnd, "continue_conversation", "0"), t0)
	s.message(event(esphome.VoiceTTSStart, "text", "It is eight"), t0)
	s.message(event(esphome.VoiceTTSEnd, "url", "http://ha/reply.flac"), t0)
	s.message(event(esphome.VoiceRunEnd), t0)
	if s.state != satReplying || f.mode != feedReply {
		t.Errorf("after the reply came: %s, mode %d", s.state, f.mode)
	}
	f.played(t, true)
	if s.busy() || f.holding || f.mode != feedOff {
		t.Errorf("after the reply: %s, media held %t, mode %d", s.state, f.holding, f.mode)
	}
	f.took(t, "leds sweep", "leds pulse", "play http://ha/reply.flac", "finished true", "leds off")
}

func TestSatelliteFollowUp(t *testing.T) {
	s, f := newTestSatellite()
	listening(t, s, f)
	s.message(event(esphome.VoiceSTTEnd, "text", "set a timer"), t0)
	s.message(event(esphome.VoiceIntentEnd, "continue_conversation", "1"), t0)
	s.message(event(esphome.VoiceTTSEnd, "url", "http://ha/how-long.flac"), t0)
	f.played(t, true)
	if s.state != satStarting || !f.holding {
		t.Errorf("after a reply that asks back: %s, media held %t", s.state, f.holding)
	}
	f.took(t, "leds sweep", "leds pulse", "play http://ha/how-long.flac", "finished true", "leds off", "start ", "leds steady")
	s.message(esphome.VoiceStarted{}, t0)
	s.message(event(esphome.VoiceRunEnd), t0)
	if s.busy() || f.holding {
		t.Errorf("after the follow-up ended: %s", s.state)
	}
}

func TestSatelliteStreamedReply(t *testing.T) {
	s, f := newTestSatellite()
	listening(t, s, f)
	s.message(event(esphome.VoiceSTTEnd, "text", "tell me a story"), t0)
	s.message(event(esphome.VoiceIntentProgress, "tts_start_streaming", "1"), t0)
	s.message(event(esphome.VoiceTTSEnd, "url", "http://ha/reply.flac"), t0)
	f.took(t, "leds sweep", "leds pulse", "play http://ha/stream.flac")
	f.played(t, true)
	f.took(t, "finished true", "leds off")
}

func TestSatelliteRefusesToStart(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(*satellite, *fakeVoice)
	}{
		{"not subscribed", func(s *satellite, f *fakeVoice) { s.message(esphome.VoiceSubscribed{}, t0) }},
		{"alarm", func(s *satellite, f *fakeVoice) { s.update(t0, true, false) }},
		{"muted", func(s *satellite, f *fakeVoice) { s.update(t0, false, true) }},
		{"microphones not settled", func(s *satellite, f *fakeVoice) { f.settled = false }},
		{"session behind", func(s *satellite, f *fakeVoice) { f.link = false }},
	} {
		s, f := newTestSatellite()
		c.setup(s, f)
		s.start("", t0)
		if s.busy() || f.holding || f.mode != feedOff || f.calls[len(f.calls)-1] != "leds error" {
			t.Errorf("%s: %s, media held %t, %v", c.name, s.state, f.holding, f.calls)
		}
	}
	s, f := newTestSatellite()
	listening(t, s, f)
	s.start("Okay Nabu", t0)
	if s.state != satListening || len(f.calls) != 0 {
		t.Errorf("a second start: %s %v", s.state, f.calls)
	}
}

func TestSatelliteErrorsAndTimeouts(t *testing.T) {
	steps := map[string]func(*testing.T, *satellite, *fakeVoice){
		"starting": func(t *testing.T, s *satellite, f *fakeVoice) {
			s.start("", t0)
			f.took(t, "start ", "leds steady")
		},
		"listening": listening,
		"thinking": func(t *testing.T, s *satellite, f *fakeVoice) {
			listening(t, s, f)
			s.message(event(esphome.VoiceSTTEnd), t0)
			f.took(t, "leds sweep")
		},
	}
	for name, step := range steps {
		s, f := newTestSatellite()
		step(t, s, f)
		s.message(event(esphome.VoiceError, "code", "stt-no-text-recognized", "message", "No text recognized"), t0)
		f.took(t, "leds off", "leds error")
		if s.busy() || f.holding {
			t.Errorf("error while %s: %s", name, s.state)
		}
		s.message(event(esphome.VoiceRunEnd), t0)
		f.took(t)

		s, f = newTestSatellite()
		step(t, s, f)
		wait := map[string]time.Duration{"starting": startTimeout, "listening": listenTimeout, "thinking": thinkTimeout}[name]
		s.update(t0.Add(wait), false, false)
		f.took(t)
		s.update(t0.Add(wait+time.Millisecond), false, false)
		f.took(t, "stop", "leds off", "leds error")
		if s.busy() || f.holding {
			t.Errorf("timeout while %s: %s", name, s.state)
		}
	}

	s, f := newTestSatellite()
	s.start("", t0)
	s.message(esphome.VoiceStarted{Error: true}, t0)
	f.took(t, "start ", "leds steady", "stop", "leds off", "leds error")

	s, f = newTestSatellite()
	listening(t, s, f)
	s.message(event(esphome.VoiceTTSEnd, "url", "http://ha/reply.flac"), t0)
	s.update(t0.Add(replyTimeout+time.Second), false, false)
	f.took(t, "leds pulse", "play http://ha/reply.flac", "finished false", "cancel", "leds off", "leds error")

	s, f = newTestSatellite()
	listening(t, s, f)
	s.message(event(esphome.VoiceTTSEnd, "url", "http://ha/reply.flac"), t0)
	f.played(t, false)
	f.took(t, "leds pulse", "play http://ha/reply.flac", "finished false", "leds off", "leds error")
}

func TestSatelliteAlarm(t *testing.T) {
	s, f := newTestSatellite()
	listening(t, s, f)
	s.update(t0, true, false)
	f.took(t, "stop", "leds off")
	if s.busy() || f.holding {
		t.Errorf("an alarm during listening: %s", s.state)
	}

	s, f = newTestSatellite()
	listening(t, s, f)
	s.message(event(esphome.VoiceTTSEnd, "url", "http://ha/reply.flac"), t0)
	f.took(t, "leds pulse", "play http://ha/reply.flac")
	s.update(t0, true, false)
	f.took(t, "finished false", "cancel", "leds off")
	s.message(esphome.VoiceAnnounce{URL: "http://ha/a.flac", StartConversation: true}, t0)
	f.took(t, "finished false")
	s.update(t0, false, false)
	s.start("", t0)
	if s.state != satStarting {
		t.Errorf("after the alarm: %s", s.state)
	}
}

func TestSatelliteAnnouncements(t *testing.T) {
	s, f := newTestSatellite()
	s.message(esphome.VoiceAnnounce{URL: "http://ha/tts.flac", Preannounce: "http://ha/chime.flac", Text: "Dinner", StartConversation: true}, t0)
	if s.state != satAnnouncing || !f.holding {
		t.Errorf("%s", s.state)
	}
	f.played(t, true)
	f.played(t, true)
	f.took(t, "leds pulse", "play http://ha/chime.flac", "leds pulse", "play http://ha/tts.flac", "finished true", "leds off", "start ", "leds steady")

	s, f = newTestSatellite()
	s.message(esphome.VoiceAnnounce{URL: "http://ha/tts.flac", Preannounce: "http://ha/chime.flac"}, t0)
	f.played(t, false)
	f.took(t, "leds pulse", "play http://ha/chime.flac", "finished false", "leds off", "leds error")

	s, f = newTestSatellite()
	s.update(t0, false, true)
	s.message(esphome.VoiceAnnounce{URL: "http://ha/tts.flac", StartConversation: true}, t0)
	f.played(t, true)
	f.took(t, "leds pulse", "play http://ha/tts.flac", "finished true", "leds off", "leds error")
	if s.busy() || f.holding {
		t.Errorf("start conversation while muted: %s", s.state)
	}

	s, f = newTestSatellite()
	listening(t, s, f)
	s.message(esphome.VoiceAnnounce{URL: "http://ha/tts.flac"}, t0)
	f.took(t, "stop", "leds off", "leds pulse", "play http://ha/tts.flac")
	f.played(t, true)
	f.took(t, "finished true", "leds off")
}

func TestSatelliteEnds(t *testing.T) {
	s, f := newTestSatellite()
	listening(t, s, f)
	s.update(t0, false, true)
	f.took(t, "stop", "leds off", "leds error")

	s, f = newTestSatellite()
	listening(t, s, f)
	s.message(event(esphome.VoiceTTSEnd, "url", "http://ha/reply.flac"), t0)
	s.message(esphome.VoiceSubscribed{}, t0)
	f.took(t, "leds pulse", "play http://ha/reply.flac", "cancel", "leds off", "leds error")
	if s.busy() || f.holding || f.open {
		t.Errorf("Home Assistant gone: %s, microphones open %t", s.state, f.open)
	}

	s, f = newTestSatellite()
	listening(t, s, f)
	if !s.cancel() || s.busy() || s.cancel() {
		t.Error("the play button did not end the conversation once")
	}
	f.took(t, "stop", "leds off")

	s, f = newTestSatellite()
	listening(t, s, f)
	s.message(event(esphome.VoiceTTSEnd, "url", "http://ha/reply.flac"), t0)
	done := f.dones[f.lastID]
	s.cancel()
	done(true)
	f.took(t, "leds pulse", "play http://ha/reply.flac", "finished false", "cancel", "leds off")
}

func TestConversationHoldsMediaAndYieldsToAlarms(t *testing.T) {
	c, played, f := newMediaClock(t)
	fake := &fakeVoice{link: true, settled: true}
	s := newSatellite(fake, c.media, fake, fake)
	c.voice = s
	s.message(esphome.VoiceSubscribed{On: true}, t0)
	c.s.Alarms[0] = settings.Alarm{Time: 7 * 60, Repeat: settings.Daily, Enabled: true}
	at := time.Date(2026, 12, 8, 7, 0, 0, 0, time.UTC)
	c.checkedUntil = at.Add(-time.Minute)
	round := func(now time.Time) {
		c.tick(now, true)
		s.update(now, c.sounding(), false)
		c.media.update(c.s.MediaVolume)
	}
	now := at.Add(-30 * time.Second)
	c.media.command(play("http://ha/radio"))
	round(now)
	radio := f.next("http://ha/radio")
	*played = nil

	s.start("", now)
	round(now)
	s.message(esphome.VoiceStarted{}, now)
	s.message(event(esphome.VoiceSTTEnd, "text", "what time is it"), now)
	s.message(event(esphome.VoiceTTSEnd, "url", "http://ha/reply.flac"), now)
	round(now)
	reply := f.next("http://ha/reply.flac")
	if c.media.state() != esphome.MediaPlaying || !slices.Equal(*played, []string{"hold", "stream"}) {
		t.Fatalf("while replying: state %d, %v", c.media.state(), *played)
	}
	finish(t, c.media, reply, nil)
	round(now)
	going(t, radio)
	if s.busy() || (*played)[len(*played)-1] != "unhold" || !slices.Contains(fake.calls, "finished true") {
		t.Errorf("after the reply: %s, %v, %v", s.state, *played, fake.calls)
	}

	fake.calls = nil
	s.start("", now)
	s.message(esphome.VoiceStarted{}, now)
	round(at)
	if s.busy() || c.ring == nil || !slices.Contains(fake.calls, "stop") {
		t.Errorf("an alarm during listening: %s, ring %v, %v", s.state, c.ring, fake.calls)
	}
	fake.calls = nil
	s.start("", at)
	s.message(esphome.VoiceAnnounce{URL: "http://ha/tts.flac"}, at)
	f.none()
	if s.busy() || !slices.Equal(fake.calls, []string{"leds error", "finished false"}) {
		t.Errorf("while the alarm rings: %s, %v", s.state, fake.calls)
	}

	c.tap(at.Add(time.Second))
	round(at.Add(time.Second))
	s.start("", at.Add(time.Second))
	if s.state != satStarting {
		t.Errorf("during the snooze: %s", s.state)
	}
	c.press(buttons.Press{Key: buttons.Play}, at.Add(2*time.Second))
	if s.busy() || c.media.paused {
		t.Errorf("the play button during a conversation: %s, media paused %t", s.state, c.media.paused)
	}
}
