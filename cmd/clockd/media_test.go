package main

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"smart-clock-cfw/internal/buttons"
	"smart-clock-cfw/internal/esphome"
	"smart-clock-cfw/internal/settings"
)

// fetches stands in for media.Fetch: each fetch waits for its result, or
// for its context to end.
type fetches struct {
	t     *testing.T
	calls chan fetchCall
}

type fetchCall struct {
	url    string
	ctx    context.Context
	result chan error
}

func newFetches(t *testing.T, m *mediaPlayer) *fetches {
	f := &fetches{t: t, calls: make(chan fetchCall, 8)}
	m.fetch = func(ctx context.Context, url string, out chan<- []float32, done <-chan struct{}) error {
		defer close(out)
		call := fetchCall{url, ctx, make(chan error, 1)}
		f.calls <- call
		select {
		case err := <-call.result:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return f
}

func (f *fetches) next(url string) fetchCall {
	f.t.Helper()
	select {
	case c := <-f.calls:
		if c.url != url {
			f.t.Fatalf("fetched %s, want %s", c.url, url)
		}
		return c
	case <-time.After(time.Second):
		f.t.Fatalf("%s was not fetched", url)
	}
	return fetchCall{}
}

func (f *fetches) none() {
	f.t.Helper()
	select {
	case c := <-f.calls:
		f.t.Fatalf("fetched %s", c.url)
	case <-time.After(20 * time.Millisecond):
	}
}

func cancelled(t *testing.T, c fetchCall) {
	t.Helper()
	select {
	case <-c.ctx.Done():
	case <-time.After(time.Second):
		t.Fatalf("the fetch of %s goes on", c.url)
	}
}

// finish ends a fetch and hands its end to the media player, as the main
// loop does.
func finish(t *testing.T, m *mediaPlayer, c fetchCall, err error) {
	t.Helper()
	c.result <- err
	select {
	case e := <-m.ended:
		m.end(e)
	case <-time.After(time.Second):
		t.Fatalf("no end for %s", c.url)
	}
}

func play(url string) esphome.MediaCommand { return esphome.MediaCommand{URL: url} }

func do(command int) esphome.MediaCommand {
	return esphome.MediaCommand{HasCommand: true, Command: command}
}

func TestMediaCommands(t *testing.T) {
	var played recorder
	m := newMediaPlayer(&played)
	f := newFetches(t, m)
	step := func(c esphome.MediaCommand, want esphome.MediaState) {
		t.Helper()
		m.command(c)
		m.update(5)
		if got := m.state(); got != want {
			t.Fatalf("after %+v: state %d, want %d", c, got, want)
		}
	}

	step(play("http://ha/radio"), esphome.MediaPlaying)
	radio := f.next("http://ha/radio")
	step(do(esphome.MediaPause), esphome.MediaPaused)
	cancelled(t, radio)
	step(do(esphome.MediaPlay), esphome.MediaPlaying)
	radio = f.next("http://ha/radio")

	step(play("http://ha/song"), esphome.MediaPlaying)
	cancelled(t, radio)
	song := f.next("http://ha/song")
	step(play("http://ha/song"), esphome.MediaPlaying)
	cancelled(t, song)
	song = f.next("http://ha/song")
	finish(t, m, song, nil)
	if m.state() != esphome.MediaIdle {
		t.Errorf("state %d at the end of the song, want idle", m.state())
	}

	step(play("http://ha/radio"), esphome.MediaPlaying)
	radio = f.next("http://ha/radio")
	finish(t, m, radio, errors.New("HTTP 404 Not Found"))
	if m.state() != esphome.MediaIdle {
		t.Errorf("state %d after an error, want idle", m.state())
	}

	step(play("http://ha/radio"), esphome.MediaPlaying)
	radio = f.next("http://ha/radio")
	step(do(esphome.MediaStop), esphome.MediaIdle)
	cancelled(t, radio)
	step(do(esphome.MediaPlay), esphome.MediaIdle)
	step(do(esphome.MediaToggle), esphome.MediaIdle)
	f.none()

	step(do(esphome.MediaMute), esphome.MediaIdle)
	if !m.muted || m.gain != 0 {
		t.Errorf("muted %t, gain %g", m.muted, m.gain)
	}
	step(do(esphome.MediaUnmute), esphome.MediaIdle)
	if m.muted || m.gain != volumeGain(5) {
		t.Errorf("muted %t, gain %g", m.muted, m.gain)
	}
}

func TestAnnouncementOverMedia(t *testing.T) {
	var played recorder
	m := newMediaPlayer(&played)
	f := newFetches(t, m)
	m.command(play("http://ha/radio"))
	m.update(5)
	radio := f.next("http://ha/radio")

	var results []bool
	m.announce("http://ha/tts", func(ok bool) { results = append(results, ok) })
	m.update(5)
	cancelled(t, radio)
	tts := f.next("http://ha/tts")
	if m.state() != esphome.MediaPlaying {
		t.Errorf("state %d while announcing, want playing", m.state())
	}
	finish(t, m, tts, nil)
	m.update(5)
	f.next("http://ha/radio")

	m.command(esphome.MediaCommand{URL: "http://ha/tts2", Announcement: true})
	m.update(5)
	tts = f.next("http://ha/tts2")
	finish(t, m, tts, errors.New("not a FLAC stream"))
	m.update(5)
	f.next("http://ha/radio")

	m.announce("http://ha/tts3", func(ok bool) { results = append(results, ok) })
	m.update(5)
	f.next("http://ha/tts3")
	m.toggle()
	m.update(5)
	if m.state() != esphome.MediaPaused || !slices.Equal(results, []bool{true, false}) {
		t.Errorf("the play button during an announcement: state %d, results %v; want paused and true, false", m.state(), results)
	}
	f.none()
}

func newMediaClock(t *testing.T) (*alarmClock, *recorder, *fetches) {
	played := &recorder{}
	c := &alarmClock{s: settings.Defaults(), save: func() error { return nil }, player: played, media: newMediaPlayer(played), alarmEvent: func(string, int) {}}
	c.s.Zone = time.UTC
	return c, played, newFetches(t, c.media)
}

func TestAlarmHoldsMedia(t *testing.T) {
	c, played, f := newMediaClock(t)
	c.s.Alarms[0] = settings.Alarm{Time: 7 * 60, Repeat: settings.Daily, Enabled: true}
	at := time.Date(2026, 12, 8, 7, 0, 0, 0, time.UTC)
	c.checkedUntil = at.Add(-time.Second)
	round := func(now time.Time) {
		c.tick(now, true)
		c.media.update(c.s.MediaVolume)
	}
	c.media.command(play("http://ha/radio"))
	round(at.Add(-time.Second))
	radio := f.next("http://ha/radio")
	*played = nil

	round(at)
	cancelled(t, radio)
	if want := []string{"play", "stop stream"}; !slices.Equal(*played, want) || c.media.state() != esphome.MediaPaused {
		t.Fatalf("alarm: %v, state %d; want %v and paused", *played, c.media.state(), want)
	}
	c.tap(at.Add(time.Minute))
	round(at.Add(time.Minute))
	round(at.Add(time.Duration(c.s.SnoozeMinutes+2) * time.Minute))
	f.none()
	c.press(buttons.Press{Key: buttons.Alarm}, at.Add(15*time.Minute))
	round(at.Add(15 * time.Minute))
	f.next("http://ha/radio")
	if c.media.state() != esphome.MediaPlaying {
		t.Errorf("state %d after the dismissal, want playing", c.media.state())
	}

	c.s.Alarms[0].Silent = true
	round(at.Add(24 * time.Hour))
	if c.ring == nil || c.media.state() != esphome.MediaPlaying {
		t.Errorf("a silent alarm: ring %v, state %d; want ringing and playing", c.ring, c.media.state())
	}
	f.none()
}

func TestAlarmTimeoutResumesMedia(t *testing.T) {
	c, _, f := newMediaClock(t)
	c.s.Alarms[0] = settings.Alarm{Time: 7 * 60, Repeat: settings.Daily, Enabled: true}
	at := time.Date(2026, 12, 8, 7, 0, 0, 0, time.UTC)
	c.checkedUntil = at.Add(-time.Second)
	c.media.command(play("http://ha/radio"))
	c.media.command(do(esphome.MediaPause))
	c.tick(at, true)
	c.media.update(5)
	f.none()
	c.media.command(do(esphome.MediaPlay))
	c.media.update(5)
	f.none()
	c.tick(at.Add(time.Duration(c.s.RingTimeoutMinutes)*time.Minute), true)
	c.media.update(5)
	f.next("http://ha/radio")
}

func TestMediaButtons(t *testing.T) {
	c, played, f := newMediaClock(t)
	c.unlock = func(time.Time) { *played = append(*played, "unlock") }
	now := time.Now()
	press := func(key buttons.Key, kind buttons.Kind) {
		c.press(buttons.Press{Key: key, Kind: kind}, now)
		c.media.update(c.s.MediaVolume)
	}

	press(buttons.Play, buttons.Short)
	press(buttons.Plus, buttons.Short)
	if c.lightOn || c.s.Volume != 6 || c.s.MediaVolume != 5 || !slices.Equal(*played, []string{"play"}) {
		t.Errorf("idle: light %t, volume %d, media volume %d, %v", c.lightOn, c.s.Volume, c.s.MediaVolume, *played)
	}
	press(buttons.Minus, buttons.Long)
	if !c.lightOn {
		t.Error("holding minus did not switch the night light on")
	}
	press(buttons.Play, buttons.Long)
	f.none()

	c.media.command(play("http://ha/radio"))
	c.media.update(c.s.MediaVolume)
	radio := f.next("http://ha/radio")
	*played = nil
	press(buttons.Minus, buttons.Short)
	press(buttons.Minus, buttons.Short)
	press(buttons.Play, buttons.Short)
	cancelled(t, radio)
	if c.s.MediaVolume != 3 || c.s.Volume != 6 || c.media.state() != esphome.MediaPaused || !c.lightOn {
		t.Errorf("media: volume %d, media volume %d, state %d, light %t", c.s.Volume, c.s.MediaVolume, c.media.state(), c.lightOn)
	}
	press(buttons.Plus, buttons.Short)
	press(buttons.Play, buttons.Short)
	f.next("http://ha/radio")
	press(buttons.Minus, buttons.Long)
	if c.s.MediaVolume != 4 || c.media.state() != esphome.MediaPlaying || c.lightOn || slices.Contains(*played, "play") {
		t.Errorf("media volume %d, state %d, light %t, %v", c.s.MediaVolume, c.media.state(), c.lightOn, *played)
	}
}

func TestMediaCommandFromHomeAssistant(t *testing.T) {
	h, _, _ := newTestHomeAssistant(t)
	old := commandEvery
	commandEvery = 0
	t.Cleanup(func() { commandEvery = old })
	var got []request
	h.apply = func(r request) []string { got = append(got, r); return nil }
	s := settings.Defaults()
	for _, tc := range []struct {
		c      esphome.MediaCommand
		volume int
	}{
		{esphome.MediaCommand{HasVolume: true, Volume: 0.3}, 3},
		{esphome.MediaCommand{HasVolume: true}, 1},
		{esphome.MediaCommand{HasVolume: true, Volume: 1.7}, 10},
		{do(esphome.MediaVolumeDown), 9},
		{do(esphome.MediaVolumeUp), 10},
		{do(esphome.MediaVolumeUp), 10},
		{play("http://ha/radio"), 10},
	} {
		got = nil
		h.media.Set(tc.c)
		if len(got) != 1 || *got[0].media != tc.c || !got[0].homeAssistant {
			t.Fatalf("%+v: %+v", tc.c, got)
		}
		if got[0].change != nil {
			var problems []string
			if s, problems = got[0].change(s); problems != nil {
				t.Fatal(problems)
			}
		}
		if s.MediaVolume != tc.volume {
			t.Errorf("%+v: media volume %d, want %d", tc.c, s.MediaVolume, tc.volume)
		}
	}
}

func TestStaleEndAfterPauseAndResume(t *testing.T) {
	var played recorder
	m := newMediaPlayer(&played)
	f := newFetches(t, m)
	m.command(play("http://ha/radio"))
	m.update(5)
	radio := f.next("http://ha/radio")
	radio.result <- errors.New("the stream stalled")
	time.Sleep(20 * time.Millisecond)
	m.command(do(esphome.MediaPause))
	m.update(5)
	m.command(do(esphome.MediaPlay))
	m.update(5)
	again := f.next("http://ha/radio")
	m.end(<-m.ended)
	if m.state() != esphome.MediaPlaying {
		t.Errorf("state %d after the end of the paused stream, want playing", m.state())
	}
	select {
	case <-again.ctx.Done():
		t.Error("the resumed stream was cancelled")
	default:
	}
}

func TestAnnouncementWaitsForTheAlarm(t *testing.T) {
	var played recorder
	m := newMediaPlayer(&played)
	f := newFetches(t, m)
	m.command(play("http://ha/radio"))
	m.update(5)
	radio := f.next("http://ha/radio")
	m.hold(true)
	m.update(5)
	cancelled(t, radio)

	var results []bool
	m.announce("http://ha/tts", func(ok bool) { results = append(results, ok) })
	m.update(5)
	f.none()
	if m.state() != esphome.MediaPaused {
		t.Errorf("state %d during the alarm, want paused", m.state())
	}
	m.hold(false)
	m.update(5)
	finish(t, m, f.next("http://ha/tts"), nil)
	m.update(5)
	f.next("http://ha/radio")
	if !slices.Equal(results, []bool{true}) {
		t.Errorf("results %v, want true once", results)
	}
}
