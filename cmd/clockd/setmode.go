package main

import (
	"slices"
	"time"

	"smart-clock-cfw/internal/buttons"
	"smart-clock-cfw/internal/display"
	"smart-clock-cfw/internal/settings"
)

// setModeIdle ends set mode without saving.
const setModeIdle = 30 * time.Second

var repeatRules = []settings.Days{settings.Once, settings.Weekdays, settings.Weekend, settings.Daily}

// setMode edits the button alarm: hours, then minutes, then the repeat rule.
type setMode struct {
	step      int
	time      settings.MinuteOfDay
	repeat    settings.Days
	lastPress time.Time
}

// press reports whether set mode ends, and whether with the alarm to be saved.
func (m *setMode) press(p buttons.Press, now time.Time) (done, save bool) {
	m.lastPress = now
	if p.Kind != buttons.Short {
		return false, false
	}
	step := plusMinus(p.Key)
	switch {
	case p.Key == buttons.Alarm:
		return true, false
	case p.Key == buttons.Play:
		m.step++
		return m.step == 3, m.step == 3
	case step != 0 && m.step == 0:
		m.time = settings.MinuteOfDay((m.time.Hour()+step+24)%24*60 + m.time.Minute())
	case step != 0 && m.step == 1:
		m.time = settings.MinuteOfDay(m.time.Hour()*60 + (m.time.Minute()+step+60)%60)
	case step != 0 && m.step == 2:
		i := slices.Index(repeatRules, m.repeat)
		m.repeat = repeatRules[(i+step+len(repeatRules))%len(repeatRules)]
	}
	return false, false
}

// plusMinus is 1 for plus, -1 for minus and 0 for the other keys.
func plusMinus(k buttons.Key) int {
	return map[buttons.Key]int{buttons.Plus: 1, buttons.Minus: -1}[k]
}

func (m *setMode) expired(now time.Time) bool {
	return now.Sub(m.lastPress) >= setModeIdle
}

// frame blinks the part being set. The repeat rule is shown with the weekday
// icons; a rule of once lights the day the alarm would ring.
func (m *setMode) frame(now time.Time, loc *time.Location, hour12 bool) display.Frame {
	blinkOff := now.Nanosecond() >= 500_000_000
	text := clockText(m.time.Hour(), m.time.Minute(), hour12)
	if blinkOff && m.step == 0 {
		text = "  " + text[2:]
	}
	if blinkOff && m.step == 1 {
		text = text[:2] + "  "
	}
	f := clockFrame(text, m.time.Hour(), hour12)
	days := m.repeat
	if days == settings.Once {
		days = 1 << nextRing(settings.Alarm{Time: m.time}, now, loc).Weekday()
	}
	for d := time.Sunday; d <= time.Saturday; d++ {
		f.SetIcon(weekdayIcon(d), days.Has(d) && !(blinkOff && m.step == 2))
	}
	return f
}
