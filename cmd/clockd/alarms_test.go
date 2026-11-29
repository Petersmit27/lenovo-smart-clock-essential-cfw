package main

import (
	"testing"
	"time"

	"smart-clock-cfw/internal/settings"
)

func TestNextRing(t *testing.T) {
	ams, _ := time.LoadLocation("Europe/Amsterdam")
	at := func(month time.Month, day, hour, min int) time.Time {
		return time.Date(2026, month, day, hour, min, 0, 0, ams)
	}
	alarm := func(hour, min int, repeat settings.Days) settings.Alarm {
		return settings.Alarm{Time: settings.MinuteOfDay(hour*60 + min), Repeat: repeat, Enabled: true}
	}
	// 2026-12-04 is a Friday.
	for _, tc := range []struct {
		a     settings.Alarm
		after time.Time
		want  time.Time
	}{
		{alarm(7, 0, settings.Once), at(12, 4, 6, 0), at(12, 4, 7, 0)},
		{alarm(7, 0, settings.Once), at(12, 4, 7, 0), at(12, 5, 7, 0)},
		{alarm(7, 0, settings.Weekdays), at(12, 4, 8, 0), at(12, 7, 7, 0)},
		{alarm(9, 30, settings.Weekend), at(12, 4, 8, 0), at(12, 5, 9, 30)},
		{alarm(7, 0, settings.Days(1<<time.Thursday)), at(12, 4, 8, 0), at(12, 10, 7, 0)},
	} {
		if got := nextRing(tc.a, tc.after, ams); !got.Equal(tc.want) {
			t.Errorf("%+v after %s: %s, want %s", tc.a, tc.after, got, tc.want)
		}
	}
}

func TestNextRingDaylightSaving(t *testing.T) {
	ams, _ := time.LoadLocation("Europe/Amsterdam")
	la, _ := time.LoadLocation("America/Los_Angeles")
	fixed := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tc := range []struct {
		loc         *time.Location
		alarm       settings.MinuteOfDay
		after, want string
	}{
		{ams, 2*60 + 30, "2026-03-28T12:00:00+01:00", "2026-03-29T03:30:00+02:00"},
		{ams, 2*60 + 30, "2026-10-24T12:00:00+02:00", "2026-10-25T02:30:00+02:00"},
		{ams, 2*60 + 30, "2026-10-25T02:30:00+02:00", "2026-10-26T02:30:00+01:00"},
		{la, 2*60 + 30, "2027-03-13T12:00:00-08:00", "2027-03-14T03:30:00-07:00"},
		{la, 1*60 + 30, "2027-11-06T12:00:00-07:00", "2027-11-07T01:30:00-07:00"},
	} {
		a := settings.Alarm{Time: tc.alarm, Repeat: settings.Daily, Enabled: true}
		if got := nextRing(a, fixed(tc.after), tc.loc); !got.Equal(fixed(tc.want)) {
			t.Errorf("%s after %s: %s, want %s", tc.loc, tc.after, got, tc.want)
		}
	}
}
