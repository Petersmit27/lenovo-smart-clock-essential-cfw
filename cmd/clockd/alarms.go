package main

import (
	"time"

	"smart-clock-cfw/internal/settings"
)

// nextRing is the first time after after at which a rings, in loc. On a
// daylight saving change, a time that occurs twice rings at the first, and a
// time that does not exist rings one hour later. time.Date alone picks
// differently per zone.
func nextRing(a settings.Alarm, after time.Time, loc *time.Location) time.Time {
	day := after.In(loc)
	for i := 0; ; i++ {
		t := time.Date(day.Year(), day.Month(), day.Day()+i, a.Time.Hour(), a.Time.Minute(), 0, 0, loc)
		if t.Hour() != a.Time.Hour() {
			t = time.Date(day.Year(), day.Month(), day.Day()+i, a.Time.Hour()+1, a.Time.Minute(), 0, 0, loc)
		}
		if first := t.Add(-time.Hour); first.Hour() == t.Hour() && first.Minute() == t.Minute() {
			t = first
		}
		if t.After(after) && (a.Repeat == settings.Once || a.Repeat.Has(t.Weekday())) {
			return t
		}
	}
}

// dueAlarm finds the enabled alarm that rings first in (from, to]. Of alarms
// at the same time it prefers one with sound, because only one of them rings.
func dueAlarm(alarms []settings.Alarm, from, to time.Time, loc *time.Location) (slot int, at time.Time, ok bool) {
	for i, a := range alarms {
		if !a.Enabled {
			continue
		}
		if t := nextRing(a, from, loc); !t.After(to) && (!ok || t.Before(at) || t.Equal(at) && alarms[slot].Silent && !a.Silent) {
			slot, at, ok = i, t, true
		}
	}
	return slot, at, ok
}

// checkFrom is where the search for due alarms starts after a start of the
// daemon: the start of the current minute, so a restart in the minute of an
// alarm does not miss it, but not before the last alarm that rang, so it
// does not ring twice.
func checkFrom(now, lastAlarm time.Time) time.Time {
	from := now.Truncate(time.Minute).Add(-time.Nanosecond)
	if lastAlarm.After(from) {
		return lastAlarm
	}
	return from
}

// wakeLight is the night light level, 0 to 255, for the next enabled alarm:
// it rises over the fade time before the alarm, squared, because the eye
// sees low levels as brighter than they are.
func wakeLight(alarms []settings.Alarm, now time.Time, loc *time.Location, fade time.Duration) int {
	level := 0
	for _, a := range alarms {
		if !a.Enabled {
			continue
		}
		if left := nextRing(a, now, loc).Sub(now); left < fade {
			done := 1 - float64(left)/float64(fade)
			level = max(level, int(1+254*done*done))
		}
	}
	return level
}
