package main

import (
	"context"
	"log"
	"net/url"

	"smart-clock-cfw/internal/esphome"
	"smart-clock-cfw/internal/media"
)

// streamBuffer is how many FLAC frames wait for the speaker: Home
// Assistant's ffmpeg sends frames of 4608 samples, so about 0.8 s.
const streamBuffer = 8

type streamPlayer interface {
	PlayStream(samples <-chan []float32) <-chan struct{}
	StopStream()
	SetStreamGain(gain float64)
}

// mediaPlayer is the media player of Home Assistant: one URL, paused by the
// person, held while an alarm rings or is snoozed, and announcements that
// play over it. It belongs to the main loop. A pause closes the connection
// and the resume opens the URL again, so a radio stream resumes live and a
// file starts over.
type mediaPlayer struct {
	player streamPlayer
	fetch  func(ctx context.Context, url string, out chan<- []float32, done <-chan struct{}) error
	// ended gets a stream's end, from the goroutine that fetched it.
	ended chan mediaEnd

	url          string
	urlID        int
	paused       bool
	held         bool
	muted        bool
	announcement *announcement
	lastID       int
	running      int
	runs         int
	cancel       context.CancelFunc
	gain         float64
}

type announcement struct {
	id   int
	url  string
	done func(ok bool)
}

// mediaEnd is the end of the run-th stream; a run is never reused, as an
// id is when a paused URL resumes.
type mediaEnd struct {
	run int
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
	case m.held || m.paused && m.announcement == nil:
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

// announce plays url over the media, which resumes after it. done, if not
// nil, gets whether it played to its end.
func (m *mediaPlayer) announce(url string, done func(ok bool)) {
	m.endAnnouncement(false)
	m.lastID++
	m.announcement = &announcement{m.lastID, url, done}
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
	if e.run != m.runs || m.running == 0 {
		return
	}
	id := m.running
	m.running = 0
	if e.err != nil {
		log.Printf("media: %v", e.err)
	}
	if a := m.announcement; a != nil && a.id == id {
		m.endAnnouncement(e.err == nil)
		return
	}
	m.url, m.paused = "", false
	log.Printf("media: idle")
}

// update starts and stops the stream to match the state, and sets the
// gain. The main loop calls it after every change.
func (m *mediaPlayer) update(volume int) {
	gain := volumeGain(volume)
	if m.muted {
		gain = 0
	}
	if gain != m.gain {
		m.player.SetStreamGain(gain)
		m.gain = gain
	}
	want, url := 0, ""
	switch {
	case m.held:
	case m.announcement != nil:
		want, url = m.announcement.id, m.announcement.url
	case m.url != "" && !m.paused:
		want, url = m.urlID, m.url
	}
	if want == m.running {
		return
	}
	if m.running != 0 {
		m.cancel()
		m.player.StopStream()
	}
	m.running = want
	if want == 0 {
		return
	}
	m.runs++
	run := m.runs
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	samples := make(chan []float32, streamBuffer)
	done := m.player.PlayStream(samples)
	go func() {
		err := m.fetch(ctx, url, samples, done)
		if err == nil {
			select {
			case <-done:
			case <-ctx.Done():
			}
		}
		if ctx.Err() == nil {
			m.ended <- mediaEnd{run, err}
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
