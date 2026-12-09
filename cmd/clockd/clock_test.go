package main

import (
	"slices"
	"testing"
	"time"

	"smart-clock-cfw/internal/audio"
	"smart-clock-cfw/internal/buttons"
	"smart-clock-cfw/internal/settings"
)

func TestLit(t *testing.T) {
	now := time.Date(2026, 12, 2, 3, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		c    *alarmClock
		lit  bool
	}{
		{"idle", &alarmClock{}, false},
		{"9 s after a tap", &alarmClock{wakeUntil: now.Add(time.Second)}, true},
		{"10 s after a tap", &alarmClock{wakeUntil: now}, false},
		{"set mode", &alarmClock{set: &setMode{}}, true},
		{"reset countdown", &alarmClock{resetLeft: time.Second}, true},
		{"ringing", &alarmClock{ring: &ringing{}}, true},
		{"snoozed", &alarmClock{ring: &ringing{snoozedUntil: now.Add(time.Minute)}}, false},
	} {
		if got := tc.c.lit(now); got != tc.lit {
			t.Errorf("%s: lit %t, want %t", tc.name, got, tc.lit)
		}
	}
}

type recorder []string

func (r *recorder) Play(audio.Sound)      { *r = append(*r, "play") }
func (r *recorder) Stop()                 { *r = append(*r, "stop") }
func (r *recorder) Close()                {}
func (r *recorder) StopStream(int)        { *r = append(*r, "stop stream") }
func (r *recorder) SetStreamGain(float64) {}
func (r *recorder) HoldMedia(on bool) {
	*r = append(*r, map[bool]string{true: "hold", false: "unhold"}[on])
}

// PlayStream gives a stream that has played to its end at once.
func (r *recorder) PlayStream(int, <-chan []float32) <-chan struct{} {
	*r = append(*r, "stream")
	done := make(chan struct{})
	close(done)
	return done
}

func TestSilentAlarm(t *testing.T) {
	var events []string
	var played recorder
	c := &alarmClock{s: settings.Defaults(), save: func() error { return nil }, player: &played, media: newMediaPlayer(&played),
		alarmEvent: func(what string, _ int) { events = append(events, what) }}
	c.s.Zone = time.UTC
	c.s.Alarms[1] = settings.Alarm{Time: 7 * 60, Repeat: settings.Daily, Enabled: true, Silent: true}
	at := time.Date(2026, 12, 8, 7, 0, 0, 0, time.UTC)
	c.checkedUntil = at.Add(-time.Second)

	c.tick(at, true)
	if c.ring == nil || c.ring.slot != 1 || !c.lit(at) {
		t.Fatal("the silent alarm did not ring")
	}
	c.tap(at.Add(time.Minute))
	c.tick(at.Add(time.Duration(c.s.SnoozeMinutes+2)*time.Minute), true)
	c.press(buttons.Press{Key: buttons.Alarm, Kind: buttons.Short}, at.Add(time.Hour))
	if want := []string{"ringing", "snoozed", "ringing", "dismissed"}; !slices.Equal(events, want) || c.ring != nil {
		t.Errorf("%v, want %v", events, want)
	}
	if want := []string{"stop", "stop", "stop", "stop"}; !slices.Equal(played, want) {
		t.Errorf("the player got %v, want %v", played, want)
	}
}

func TestSilentAlarmKeepsSound(t *testing.T) {
	for _, tc := range []struct {
		name   string
		alarms []settings.Alarm
		slot   int
		want   []string
	}{
		{"silent after sound", []settings.Alarm{{Time: 7 * 60, Enabled: true}, {Time: 7*60 + 1, Enabled: true, Silent: true}}, 1, []string{"play", "play"}},
		{"sound after silent", []settings.Alarm{{Time: 7 * 60, Enabled: true, Silent: true}, {Time: 7*60 + 1, Enabled: true}}, 1, []string{"stop", "play"}},
		{"silent first, same time", []settings.Alarm{{Time: 7 * 60, Enabled: true, Silent: true}, {Time: 7 * 60, Enabled: true}}, 1, []string{"play"}},
		{"silent second, same time", []settings.Alarm{{Time: 7 * 60, Enabled: true}, {Time: 7 * 60, Enabled: true, Silent: true}}, 0, []string{"play"}},
	} {
		var played recorder
		c := &alarmClock{s: settings.Defaults(), save: func() error { return nil }, player: &played, media: newMediaPlayer(&played)}
		c.s.Zone = time.UTC
		c.s.Alarms = tc.alarms
		at := time.Date(2026, 12, 8, 7, 0, 0, 0, time.UTC)
		c.checkedUntil = at.Add(-time.Second)
		for s := time.Duration(0); s <= 2*time.Minute; s += time.Second {
			c.tick(at.Add(s), true)
		}
		if c.ring == nil || c.ring.slot != tc.slot || !slices.Equal(played, tc.want) {
			t.Errorf("%s: ring %+v, the player got %v, want slot %d and %v", tc.name, c.ring, played, tc.slot+1, tc.want)
		}
	}
}

func TestSetModeMakesAlarmAudible(t *testing.T) {
	c := &alarmClock{s: settings.Defaults(), save: func() error { return nil }}
	c.s.Alarms[0].Silent = true
	now := time.Now()
	c.press(buttons.Press{Key: buttons.Alarm, Kind: buttons.Short}, now)
	if !c.s.Alarms[0].Silent {
		t.Error("the alarm button switched off silent")
	}
	c.press(buttons.Press{Key: buttons.Alarm, Kind: buttons.Long}, now)
	for range 3 {
		c.press(buttons.Press{Key: buttons.Play, Kind: buttons.Short}, now)
	}
	if a := c.s.Alarms[0]; a.Silent || !a.Enabled {
		t.Errorf("set mode saved %+v, want an audible alarm", a)
	}
}
