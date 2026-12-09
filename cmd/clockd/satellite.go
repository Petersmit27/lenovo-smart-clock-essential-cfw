package main

import (
	"log"
	"time"

	"smart-clock-cfw/internal/esphome"
	"smart-clock-cfw/internal/leds"
)

const (
	startTimeout  = 5 * time.Second
	listenTimeout = 30 * time.Second
	thinkTimeout  = time.Minute
	replyTimeout  = 5 * time.Minute
)

type satState int

const (
	satIdle satState = iota
	satStarting
	satListening
	satThinking
	satReplying
	satAnnouncing
)

func (s satState) String() string {
	return [...]string{"idle", "starting", "listening", "thinking", "replying", "announcing"}[s]
}

type voiceLink interface {
	VoiceStart(wakeWord string) bool
	VoiceStop() bool
	VoiceAudioEnd() bool
	VoiceAnnounceFinished(ok bool) bool
}

type voicePlayer interface {
	announce(url string, done func(ok bool)) int
	cancel(id int)
	converse(on bool)
}

type ledPatterns interface{ Show(leds.Pattern) }

type micControl interface {
	setOpen(on bool)
	setMode(m feedMode)
	ready() bool
}

// satellite is the voice assistant of Home Assistant's Assist: it asks Home
// Assistant to start a run, streams the microphones while Home Assistant
// listens, and plays the reply and announcements with the media player. It
// belongs to the main loop; the network and the microphones run in their
// own goroutines.
type satellite struct {
	ha    voiceLink
	media voicePlayer
	leds  ledPatterns
	mic   micControl

	state      satState
	deadline   time.Time
	subscribed bool
	blocked    bool
	muted      bool
	// again: Home Assistant asked for a follow-up, a run that starts when
	// the reply has played.
	again bool
	// runURL is the reply's URL from the start of the run, for a reply
	// that streams before the run has its text.
	runURL string
	// played counts the satellite's announcements, so that the end of one
	// that was replaced is ignored; mediaID is the media player's id of the
	// one that plays.
	played  int
	mediaID int
	// next is the announcement to play after the preannouncement, and
	// follow whether a run starts after it.
	next   string
	follow bool
}

func newSatellite(ha voiceLink, media voicePlayer, lights ledPatterns, mic micControl) *satellite {
	return &satellite{ha: ha, media: media, leds: lights, mic: mic}
}

func (s *satellite) busy() bool { return s.state != satIdle }

// start begins a conversation, as the wake word will. wakeWord is the
// phrase heard, empty for none.
func (s *satellite) start(wakeWord string, now time.Time) {
	why := ""
	switch {
	case s.busy():
		log.Printf("voice: start ignored, already %s", s.state)
		return
	case !s.subscribed:
		why = "Home Assistant is not connected"
	case s.blocked:
		why = "an alarm rings"
	case s.muted:
		why = "the microphones are muted"
	case !s.mic.ready():
		why = "the microphones are not ready"
	}
	if why != "" {
		log.Printf("voice: no conversation, %s", why)
		s.fail()
		return
	}
	s.run(wakeWord, now)
}

func (s *satellite) run(wakeWord string, now time.Time) {
	if !s.ha.VoiceStart(wakeWord) {
		log.Printf("voice: the start request could not be sent")
		s.media.converse(false)
		s.fail()
		return
	}
	s.again, s.runURL = false, ""
	s.media.converse(true)
	s.leds.Show(leds.Steady)
	s.enter(satStarting, now, startTimeout)
}

func (s *satellite) enter(state satState, now time.Time, timeout time.Duration) {
	if state != s.state {
		log.Printf("voice: %s", state)
	}
	s.state, s.deadline = state, now.Add(timeout)
}

// message handles what Home Assistant sends.
func (s *satellite) message(m esphome.VoiceMessage, now time.Time) {
	switch m := m.(type) {
	case esphome.VoiceSubscribed:
		s.subscribed = m.On
		s.mic.setOpen(m.On)
		if !m.On && s.busy() {
			log.Printf("voice: Home Assistant went away during the conversation")
			s.end(false)
			s.fail()
		}
	case esphome.VoiceStarted:
		switch {
		case s.state != satStarting:
		case m.Error:
			log.Printf("voice: Home Assistant could not start a run")
			s.abort()
		default:
			s.enter(satListening, now, listenTimeout)
			s.mic.setMode(feedMic)
		}
	case esphome.VoiceEvent:
		s.event(m, now)
	case esphome.VoiceAnnounce:
		s.announce(m, now)
	}
}

func (s *satellite) event(e esphome.VoiceEvent, now time.Time) {
	if s.state != satStarting && s.state != satListening && s.state != satThinking && s.state != satReplying {
		return
	}
	switch e.Type {
	case esphome.VoiceRunStart:
		s.runURL = e.Data["url"]
	case esphome.VoiceSTTVADEnd, esphome.VoiceSTTEnd:
		if e.Type == esphome.VoiceSTTEnd {
			debugf("voice: heard %q", e.Data["text"])
		}
		if s.state == satStarting || s.state == satListening {
			s.mic.setMode(feedOff)
			s.leds.Show(leds.Sweep)
			s.enter(satThinking, now, thinkTimeout)
		}
	case esphome.VoiceIntentEnd:
		s.again = e.Data["continue_conversation"] == "1"
	case esphome.VoiceIntentProgress:
		if e.Data["tts_start_streaming"] == "1" && s.runURL != "" && s.state != satReplying {
			s.reply(s.runURL, now)
		}
	case esphome.VoiceTTSEnd:
		if s.state != satReplying && e.Data["url"] != "" {
			s.reply(e.Data["url"], now)
		}
	case esphome.VoiceRunEnd:
		if s.state != satReplying {
			s.end(false)
		}
	case esphome.VoiceError:
		log.Printf("voice: Home Assistant: %s: %s", e.Data["code"], e.Data["message"])
		if s.state == satReplying {
			s.ha.VoiceAnnounceFinished(false)
		}
		s.end(false)
		s.fail()
	}
}

func (s *satellite) reply(url string, now time.Time) {
	s.play(url, func(ok bool) {
		s.ha.VoiceAnnounceFinished(ok)
		if s.again && ok {
			s.followUp(time.Now())
			return
		}
		s.end(false)
	})
	s.enter(satReplying, now, replyTimeout)
}

// followUp starts the run Home Assistant asked for after a reply or an
// announcement, if nothing has come in its way.
func (s *satellite) followUp(now time.Time) {
	switch {
	case !s.subscribed || s.blocked:
		s.end(false)
	case s.muted || !s.mic.ready():
		log.Printf("voice: no follow-up, the microphones are muted or not ready")
		s.end(false)
		s.fail()
	default:
		s.follow = false
		s.end(true)
		s.run("", now)
	}
}

// announce plays an announcement from Home Assistant, first its
// preannouncement, and starts a run after it when asked. While an alarm
// rings it is refused. What it replaces ends without a message: Home
// Assistant ends its own run before it announces, and would take an
// announce finished now as the end of the new announcement.
func (s *satellite) announce(a esphome.VoiceAnnounce, now time.Time) {
	if s.busy() {
		log.Printf("voice: an announcement ends the %s", s.state)
		s.follow = false
		s.end(false)
	}
	if s.blocked {
		log.Printf("voice: announcement refused, an alarm rings")
		s.ha.VoiceAnnounceFinished(false)
		if a.StartConversation {
			s.decline()
		}
		return
	}
	s.next, s.follow = a.URL, a.StartConversation
	url := a.URL
	if a.Preannounce != "" {
		url = a.Preannounce
	} else {
		s.next = ""
	}
	debugf("voice: announcing %q", a.Text)
	s.media.converse(true)
	s.playAnnouncement(url, now)
	s.enter(satAnnouncing, now, replyTimeout)
}

func (s *satellite) playAnnouncement(url string, now time.Time) {
	s.play(url, func(ok bool) {
		if s.next != "" && ok {
			url := s.next
			s.next = ""
			s.playAnnouncement(url, time.Now())
			return
		}
		s.next = ""
		s.ha.VoiceAnnounceFinished(ok)
		if s.follow && ok {
			s.followUp(time.Now())
			return
		}
		s.end(false)
	})
}

// play announces url with the media player and calls done in the main loop
// when it has played, unless the satellite has gone on to something else.
func (s *satellite) play(url string, done func(ok bool)) {
	s.played++
	n := s.played
	s.leds.Show(leds.Pulse)
	s.mic.setMode(feedReply)
	s.mediaID = s.media.announce(url, func(ok bool) {
		if n != s.played {
			return
		}
		s.played++
		if ok {
			done(ok)
			return
		}
		log.Printf("voice: the %s did not play to its end", map[bool]string{true: "reply", false: "announcement"}[s.state == satReplying])
		done(ok)
		s.fail()
	})
}

// stop ends the conversation or the announcement, telling Home Assistant.
func (s *satellite) stop() {
	switch s.state {
	case satStarting, satListening, satThinking:
		s.ha.VoiceStop()
	case satReplying, satAnnouncing:
		s.ha.VoiceAnnounceFinished(false)
	}
	s.end(false)
}

func (s *satellite) abort() {
	s.ha.VoiceStop()
	s.end(false)
	s.fail()
}

// end goes back to idle. keepMedia leaves the media held for a run that
// follows at once.
func (s *satellite) end(keepMedia bool) {
	if s.state == satIdle {
		return
	}
	if s.state == satReplying || s.state == satAnnouncing {
		s.played++
		s.media.cancel(s.mediaID)
	}
	s.mic.setMode(feedOff)
	s.leds.Show(leds.Off)
	if !keepMedia {
		s.media.converse(false)
	}
	if s.follow {
		s.decline()
	}
	s.next, s.follow, s.again = "", false, false
	s.enter(satIdle, time.Time{}, 0)
}

// decline ends the conversation an announcement asked for before it starts,
// with a run whose audio ends at once: Home Assistant's ask_question waits
// for the end of a run without a timeout, and refuses every announcement
// until then.
func (s *satellite) decline() {
	log.Printf("voice: the conversation after the announcement does not start")
	if s.ha.VoiceStart("") {
		s.ha.VoiceAudioEnd()
	}
}

func (s *satellite) fail() { s.leds.Show(leds.Error) }

// cancel ends a conversation at the play button, and reports whether there
// was one.
func (s *satellite) cancel() bool {
	if !s.busy() {
		return false
	}
	log.Printf("voice: stopped with the play button")
	s.stop()
	return true
}

// update takes what the main loop knows: an alarm with sound rings, or the
// microphones are muted. Either ends a conversation; an alarm also ends an
// announcement. It also ends whatever waited too long.
func (s *satellite) update(now time.Time, ringing, muted bool) {
	s.blocked, s.muted = ringing, muted
	switch {
	case ringing && s.busy():
		log.Printf("voice: an alarm ends the %s", s.state)
		s.stop()
	case muted && (s.state == satStarting || s.state == satListening):
		log.Printf("voice: the microphones were muted")
		s.abort()
	case s.busy() && now.After(s.deadline):
		log.Printf("voice: gave up waiting while %s", s.state)
		s.stop()
		s.fail()
	}
}
