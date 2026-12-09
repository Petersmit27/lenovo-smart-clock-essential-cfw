package main

import (
	"fmt"
	"log"
	"math"
	"os"
	"strconv"
	"time"

	"smart-clock-cfw/internal/audio"
	"smart-clock-cfw/internal/buttons"
	"smart-clock-cfw/internal/display"
	"smart-clock-cfw/internal/settings"
	"smart-clock-cfw/internal/weather"
)

const (
	nightLightPath = "/sys/class/leds/night_light/brightness"
	messageTime    = 3 * time.Second
	wakeTime       = 10 * time.Second
	rampUp         = 30 * time.Second
	pulsePeriod    = 3 * time.Second
	// homeAssistantSave is the least time between two saves for changes
	// from Home Assistant, so that a burst of them writes the flash twice.
	homeAssistantSave = 5 * time.Second
)

// alarmClock is the behaviour on top of the hardware: alarms, ringing, the
// buttons, the volumes, the media player and the night light.
type alarmClock struct {
	s          settings.Settings
	save       func() error
	reset      func()
	unlock     func(now time.Time)
	dismiss    func()
	alarmEvent func(what string, slot int)
	player     player
	media      *mediaPlayer
	voice      *satellite
	chime      []float32
	beep       []float32

	// checkedUntil is the end of the last search for due alarms; zero while
	// the time is not valid.
	checkedUntil time.Time
	ring         *ringing
	set          *setMode
	message      display.Frame
	messageUntil time.Time
	wakeUntil    time.Time
	resetLeft    time.Duration
	lightOn      bool
	lightLevel   int
	pulseStop    chan struct{}
	pulseDone    chan struct{}
	saveAt       time.Time
	savedAt      time.Time
	weather      weather.Current
	alerts       weather.Alerts
	haWeather    haFeed
	haAlerts     haFeed
}

type player interface {
	Play(audio.Sound)
	Stop()
	Close()
}

type ringing struct {
	slot         int
	silent       bool
	started      time.Time
	snoozedUntil time.Time
}

func (r *ringing) snoozed() bool { return !r.snoozedUntil.IsZero() }

func (c *alarmClock) tick(now time.Time, valid bool) {
	if !valid {
		c.checkedUntil = time.Time{}
	} else {
		if c.checkedUntil.IsZero() {
			c.checkedUntil = now
		}
		from := c.checkedUntil
		if c.s.LastAlarm.After(from) {
			from = c.s.LastAlarm
		}
		if slot, at, ok := dueAlarm(c.s.Alarms, from, now, c.s.Zone); ok {
			c.startRinging(slot, at, now)
		}
		c.checkedUntil = now
	}
	if r := c.ring; r != nil && r.snoozed() && now.After(r.snoozedUntil) {
		log.Printf("alarm %d: snooze over", r.slot+1)
		r.started, r.snoozedUntil = now, time.Time{}
		c.playAlarm()
		c.event("ringing")
	}
	if r := c.ring; r != nil && !r.snoozed() && now.Sub(r.started) >= time.Duration(c.s.RingTimeoutMinutes)*time.Minute {
		log.Printf("alarm %d: stopped after %d minutes", r.slot+1, c.s.RingTimeoutMinutes)
		c.stopRinging()
		c.event("timeout")
	}
	if c.set != nil && c.set.expired(now) {
		log.Printf("set mode: left without saving")
		c.set = nil
	}
}

func (c *alarmClock) startRinging(slot int, at, now time.Time) {
	a := &c.s.Alarms[slot]
	silent := a.Silent && (c.ring == nil || c.ring.silent)
	log.Printf("alarm %d: ringing for %s%s", slot+1, at.Format("Mon 15:04 MST"), silentText(silent))
	if a.Repeat == settings.Once {
		a.Enabled = false
	}
	c.s.LastAlarm = at
	c.save()
	c.ring = &ringing{slot: slot, silent: silent, started: now}
	c.set = nil
	c.playAlarm()
	c.event("ringing")
}

// playAlarm holds the media for an alarm with sound. A silent alarm leaves
// it playing, as it is meant for an automation that plays something else.
func (c *alarmClock) playAlarm() {
	c.media.hold(!c.ring.silent)
	if c.ring.silent {
		c.player.Stop()
		return
	}
	c.player.Play(audio.Sound{Clip: c.chime, Gain: volumeGain(c.s.Volume), Loop: true, RampUp: rampUp})
}

func (c *alarmClock) event(what string) {
	if c.alarmEvent != nil {
		c.alarmEvent(what, c.ringingSlot())
	}
}

// ringingSlot is the number of the alarm that rings or is snoozed, 0 for none.
func (c *alarmClock) ringingSlot() int {
	if c.ring == nil {
		return 0
	}
	return c.ring.slot + 1
}

func (c *alarmClock) stopRinging() {
	c.player.Stop()
	c.media.hold(false)
	c.ring = nil
}

func (c *alarmClock) tap(now time.Time) {
	r := c.ring
	if r == nil || r.snoozed() {
		c.dismiss()
		return
	}
	r.snoozedUntil = now.Add(time.Duration(c.s.SnoozeMinutes) * time.Minute)
	log.Printf("alarm %d: snoozed for %d minutes", r.slot+1, c.s.SnoozeMinutes)
	c.player.Stop()
	c.event("snoozed")
}

func (c *alarmClock) press(p buttons.Press, now time.Time) {
	switch {
	case p.Kind == buttons.Reset:
		log.Printf("buttons: alarm and minus held for %s", buttons.ResetHold)
		c.reset()
	case c.ring != nil && p.Key == buttons.Alarm:
		log.Printf("alarm %d: dismissed", c.ring.slot+1)
		c.stopRinging()
		c.event("dismissed")
	case c.ring != nil && !c.ring.snoozed():
	case c.set != nil:
		if done, save := c.set.press(p, now); done {
			if save {
				c.s.Alarms[0] = settings.Alarm{Time: c.set.time, Repeat: c.set.repeat, Enabled: true}
				c.save()
				log.Printf("set mode: alarm 1 set to %s", describe(c.s.Alarms[0]))
			} else {
				log.Printf("set mode: left without saving")
			}
			c.set = nil
		}
	case p.Key == buttons.Alarm && p.Kind == buttons.Long:
		a := c.s.Alarms[0]
		c.set = &setMode{time: a.Time, repeat: a.Repeat, lastPress: now}
		log.Printf("set mode: alarm 1")
	case p.Key == buttons.Alarm:
		a := &c.s.Alarms[0]
		a.Enabled = !a.Enabled
		c.save()
		log.Printf("alarm 1: %s", describe(*a))
		c.show(clockFrame(clockText(a.Time.Hour(), a.Time.Minute(), c.hour12()), a.Time.Hour(), c.hour12()), now)
		c.message.SetIcon("alarm", a.Enabled)
	case p.Key == buttons.Minus && p.Kind == buttons.Long:
		c.lightOn = !c.lightOn
		log.Printf("night light %s", onOff(c.lightOn))
	case (p.Key == buttons.Plus || p.Key == buttons.Minus) && c.media.active():
		c.s.MediaVolume = min(max(c.s.MediaVolume+plusMinus(p.Key), settings.MinVolume), settings.MaxVolume)
		c.save()
		log.Printf("media volume %d", c.s.MediaVolume)
		c.showVolume(c.s.MediaVolume, now)
	case p.Key == buttons.Plus || p.Key == buttons.Minus:
		c.s.Volume = min(max(c.s.Volume+plusMinus(p.Key), settings.MinVolume), settings.MaxVolume)
		c.save()
		log.Printf("volume %d", c.s.Volume)
		c.showVolume(c.s.Volume, now)
		c.player.Play(audio.Sound{Clip: c.beep, Gain: volumeGain(c.s.Volume)})
	case p.Key == buttons.Play && p.Kind == buttons.Long:
		log.Printf("buttons: play held for 2 s")
		c.unlock(now)
	case p.Key == buttons.Play && c.voice != nil && c.voice.cancel():
	case p.Key == buttons.Play:
		c.media.toggle()
	}
}

func (c *alarmClock) showVolume(volume int, now time.Time) {
	var f display.Frame
	f.SetTime(fmt.Sprintf("%4d", volume))
	c.show(f, now)
}

// change applies a change from the web UI or Home Assistant, checked by
// r.change. The web UI's is saved at once. Home Assistant's is saved at once
// too, unless its last save is less than homeAssistantSave ago: then it is
// saved that long after the last one, with any that follow it.
func (c *alarmClock) change(r request, now time.Time) []string {
	s := c.s
	if r.change != nil {
		var problems []string
		if s, problems = r.change(c.s); problems != nil {
			return problems
		}
	}
	c.s = s
	if r.nightLight != nil {
		c.lightOn = *r.nightLight
	}
	if r.media != nil {
		c.media.command(*r.media)
	}
	switch {
	case r.change == nil:
	case r.homeAssistant:
		if c.saveAt.IsZero() {
			c.saveAt = c.savedAt.Add(homeAssistantSave)
		}
		c.saveDue(now)
	default:
		err := c.save()
		log.Printf("settings changed in the web UI")
		logSettings(c.s)
		if err != nil {
			return []string{"saving the settings failed: " + err.Error()}
		}
	}
	return nil
}

// saveDue saves a change from Home Assistant once it is due.
func (c *alarmClock) saveDue(now time.Time) {
	if !c.saveAt.IsZero() && !now.Before(c.saveAt) {
		c.save()
		c.saveAt, c.savedAt = time.Time{}, now
	}
}

// sounding: an alarm with sound rings, not snoozed.
func (c *alarmClock) sounding() bool { return c.ring != nil && !c.ring.snoozed() && !c.ring.silent }

// busy: the digits are in use by the person at the clock.
func (c *alarmClock) busy() bool { return c.set != nil || c.resetLeft > 0 }

// lit: the display shows even when it is off because of the light level.
func (c *alarmClock) lit(now time.Time) bool {
	return now.Before(c.wakeUntil) || c.busy() || c.ring != nil && !c.ring.snoozed()
}

func (c *alarmClock) show(f display.Frame, now time.Time) {
	c.message, c.messageUntil = f, now.Add(messageTime)
}

func (c *alarmClock) hour12() bool { return c.s.TimeFormat == "12h" }

// frame is the clock face, or set mode, or a message. The alarm icon blinks
// while an alarm rings or is snoozed.
func (c *alarmClock) frame(now time.Time, valid, muted bool) display.Frame {
	alarmIcon := false
	for _, a := range c.s.Alarms {
		alarmIcon = alarmIcon || a.Enabled
	}
	if c.ring != nil {
		alarmIcon = now.Nanosecond() < 500_000_000
	}
	f := face(now.In(c.s.Zone), valid, c.hour12(), muted, alarmIcon)
	if c.set != nil {
		f = c.set.frame(now, c.s.Zone, c.hour12())
	} else if now.Before(c.messageUntil) {
		f = c.message
	}
	if c.resetLeft > 0 {
		f = display.Frame{}
		f.SetTime(fmt.Sprintf("%4d", int(math.Ceil(c.resetLeft.Seconds()))))
	}
	f.SetIcon("mic_muted", muted)
	if valid {
		w, a, alertsOn := c.shownWeather(now)
		showWeather(&f, w, a, alertsOn, c.s.TemperatureUnit, now)
	}
	return f
}

// updateNightLight writes the night light when its level changes: the level
// set by holding minus, or the wake-up light before and while an alarm
// rings, whichever is brighter.
func (c *alarmClock) updateNightLight(now time.Time, valid, code bool) {
	if code && c.pulseStop == nil {
		c.pulseStop, c.pulseDone = make(chan struct{}), make(chan struct{})
		go pulseNightLight(c.pulseStop, c.pulseDone)
		c.lightLevel = -1
	}
	if code {
		return
	}
	if c.pulseStop != nil {
		close(c.pulseStop)
		<-c.pulseDone
		c.pulseStop = nil
	}
	level := 0
	if c.lightOn {
		level = c.s.NightLightLevel
	}
	if c.s.WakeLight && valid {
		level = max(level, wakeLight(c.s.Alarms, now, c.s.Zone, time.Duration(c.s.WakeLightMinutes)*time.Minute))
		if c.ring != nil {
			level = 255
		}
	}
	if level == c.lightLevel {
		return
	}
	if err := os.WriteFile(nightLightPath, []byte(strconv.Itoa(level)), 0); err != nil {
		log.Printf("night light: %v", err)
		return
	}
	if (level == 0) != (c.lightLevel <= 0) {
		log.Printf("night light %d", level)
	} else {
		debugf("night light %d", level)
	}
	c.lightLevel = level
}

// pulseNightLight breathes the night light, 0 to 255 and back along a sine
// over pulsePeriod in 20 ms steps, to draw attention to the code on the
// display, until stop is closed.
func pulseNightLight(stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	start := time.Now()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case now := <-tick.C:
			phase := float64(now.Sub(start)%pulsePeriod) / float64(pulsePeriod)
			level := int(math.Round((1 - math.Cos(2*math.Pi*phase)) / 2 * 255))
			os.WriteFile(nightLightPath, []byte(strconv.Itoa(level)), 0)
		}
	}
}

func describe(a settings.Alarm) string {
	repeat, _ := a.Repeat.MarshalText()
	return fmt.Sprintf("%02d:%02d %s, %s%s", a.Time.Hour(), a.Time.Minute(), repeat, onOff(a.Enabled), silentText(a.Silent))
}

func silentText(silent bool) string {
	if silent {
		return ", silent"
	}
	return ""
}
