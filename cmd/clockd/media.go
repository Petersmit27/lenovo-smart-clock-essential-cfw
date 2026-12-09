package main

import (
	"context"
	"log"
	"net/url"

	"smart-clock-cfw/internal/audio"
	"smart-clock-cfw/internal/esphome"
	"smart-clock-cfw/internal/media"
)

// streamBuffer is how many FLAC frames wait for the speaker: Home
// Assistant's ffmpeg sends frames of 4608 samples, so about 0.8 s.
const streamBuffer = 8

type streamPlayer interface {
	PlayStream(slot int, samples <-chan []float32) <-chan struct{}
	StopStream(slot int)
	HoldMedia(on bool)
	SetStreamGain(gain float64)
}

// mediaPlayer is the media player of Home Assistant: one URL, paused by the
// person, held while an alarm rings or is snoozed, and announcements that
// play over it. It belongs to the main loop. Each URL is opened once: a
// pause or a hold leaves its connection open and unread, because a URL of
// Home Assistant's proxy stops working once Home Assistant makes the next
// one.
type mediaPlayer struct {
	player streamPlayer
	fetch  func(ctx context.Context, url string, out chan<- []float32, done <-chan struct{}) error
	// ended gets a stream's end, from the goroutine that fetched it.
	ended chan mediaEnd

	url          string
	urlID        int
	paused       bool
	held         bool
	conversing   bool
	muted        bool
	announcement *announcement
	lastID       int
	fetches      [2]fetching
	holding      bool
	gain         float64
}

type announcement struct {
	id   int
	url  string
	done func(ok bool)
}

type fetching struct {
	id     int
	cancel context.CancelFunc
}

type mediaEnd struct {
	id  int
	err error
}

func newMediaPlayer(p streamPlayer) *mediaPlayer {
	return &mediaPlayer{player: p, fetch: media.Fetch, ended: make(chan mediaEnd), gain: -1}
}

// active: media plays or is paused, so plus and minus set its volume.
func (m *mediaPlayer) active() bool { return m.url != "" || m.announcement != nil }

func (m *mediaPlayer) state() esphome.MediaState {
	switch {
	case !m.active():
		return esphome.MediaIdle
	case m.announcement == nil && (m.held || m.paused || m.conversing):
		return esphome.MediaPaused
	}
	return esphome.MediaPlaying
}

func (m *mediaPlayer) command(c esphome.MediaCommand) {
	switch {
	case c.URL != "" && c.Announcement:
		m.announce(c.URL, nil)
	case c.URL != "":
		m.lastID++
		m.url, m.urlID, m.paused = c.URL, m.lastID, false
	}
	if !c.HasCommand {
		return
	}
	switch c.Command {
	case esphome.MediaPlay:
		m.paused = false
	case esphome.MediaPause:
		m.pause()
	case esphome.MediaToggle:
		m.toggle()
	case esphome.MediaStop:
		m.endAnnouncement(false)
		m.url, m.paused = "", false
	case esphome.MediaMute, esphome.MediaUnmute:
		m.muted = c.Command == esphome.MediaMute
	}
}

// announce plays url over the media, which resumes after it, and returns
// its id. done, if not nil, gets whether it played to its end. While an
// alarm rings, it waits behind the chime.
func (m *mediaPlayer) announce(url string, done func(ok bool)) int {
	m.endAnnouncement(false)
	m.lastID++
	m.announcement = &announcement{m.lastID, url, done}
	return m.lastID
}

// cancel ends the announcement with this id, if it still plays.
func (m *mediaPlayer) cancel(id int) {
	if a := m.announcement; a != nil && a.id == id {
		m.endAnnouncement(false)
	}
}

// converse holds the media while the voice assistant listens and replies.
func (m *mediaPlayer) converse(on bool) {
	if on != m.conversing && m.url != "" {
		log.Printf("media: %s", map[bool]string{true: "held for the voice assistant", false: "the voice assistant is done"}[on])
	}
	m.conversing = on
}

func (m *mediaPlayer) endAnnouncement(ok bool) {
	if a := m.announcement; a != nil {
		m.announcement = nil
		if a.done != nil {
			a.done(ok)
		}
	}
}

// pause also ends an announcement, so that the play button silences the
// clock whatever plays.
func (m *mediaPlayer) pause() {
	m.endAnnouncement(false)
	m.paused = m.url != ""
}

func (m *mediaPlayer) toggle() {
	if !m.active() {
		return
	}
	if m.paused && m.announcement == nil {
		m.paused = false
		log.Printf("media: resumed")
		return
	}
	m.pause()
	log.Printf("media: paused")
}

// hold pauses the media while an alarm rings or is snoozed, without
// changing the person's pause.
func (m *mediaPlayer) hold(on bool) {
	if on != m.held && m.active() {
		log.Printf("media: %s", map[bool]string{true: "held for the alarm", false: "the alarm is over"}[on])
	}
	m.held = on
}

func (m *mediaPlayer) end(e mediaEnd) {
	for slot := range m.fetches {
		if f := &m.fetches[slot]; f.id == e.id && f.id != 0 {
			f.cancel()
			*f = fetching{}
			if e.err != nil {
				log.Printf("media: %v", e.err)
			}
			if slot == audio.Announcement {
				m.endAnnouncement(e.err == nil)
				return
			}
			m.url, m.paused = "", false
			log.Printf("media: idle")
		}
	}
}

// update starts and stops the streams to match the state, and sets the
// gain and the hold. The main loop calls it after every change.
func (m *mediaPlayer) update(volume int) {
	gain := volumeGain(volume)
	if m.muted {
		gain = 0
	}
	if gain != m.gain {
		m.player.SetStreamGain(gain)
		m.gain = gain
	}
	if hold := m.paused || m.held || m.conversing; hold != m.holding {
		m.player.HoldMedia(hold)
		m.holding = hold
	}
	if m.url == "" {
		m.sync(audio.Media, 0, "")
	} else {
		m.sync(audio.Media, m.urlID, m.url)
	}
	if a := m.announcement; a == nil {
		m.sync(audio.Announcement, 0, "")
	} else {
		m.sync(audio.Announcement, a.id, a.url)
	}
}

// sync makes the fetch in slot the one of id, 0 for none.
func (m *mediaPlayer) sync(slot, id int, url string) {
	f := &m.fetches[slot]
	if f.id == id {
		return
	}
	if f.id != 0 {
		f.cancel()
		m.player.StopStream(slot)
	}
	*f = fetching{}
	if id == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	*f = fetching{id, cancel}
	samples := make(chan []float32, streamBuffer)
	done := m.player.PlayStream(slot, samples)
	go func() {
		err := m.fetch(ctx, url, samples, done)
		if err == nil {
			select {
			case <-done:
			case <-ctx.Done():
			}
		}
		if ctx.Err() == nil {
			m.ended <- mediaEnd{id, err}
		}
	}()
}

// redact leaves the query out of a URL for the log: Home Assistant signs
// media URLs with a token there.
func redact(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return "a URL that does not parse"
	}
	p.RawQuery, p.User = "", nil
	return p.String()
}
