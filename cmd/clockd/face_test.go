package main

import (
	"testing"
	"time"

	"smart-clock-cfw/internal/display"
)

func TestFace(t *testing.T) {
	at := func(hour, min, millis int) time.Time {
		return time.Date(2026, 12, 2, hour, min, 0, millis*1e6, time.UTC)
	}
	var want display.Frame
	want.SetIcon("wednesday", true)
	want.SetColon(true)

	for _, tc := range []struct {
		now    time.Time
		hour12 bool
		digits string
		icon   string
	}{
		{at(7, 5, 0), false, "0705", ""},
		{at(0, 30, 0), true, "1230", "am"},
		{at(7, 5, 0), true, " 705", "am"},
		{at(12, 0, 0), true, "1200", "pm"},
		{at(23, 59, 0), true, "1159", "pm"},
	} {
		w := want
		w.SetTime(tc.digits)
		if tc.icon != "" {
			w.SetIcon(tc.icon, true)
		}
		if got := face(tc.now, true, tc.hour12, false, false); got != w {
			t.Errorf("%s 12h=%t: % x, want % x", tc.now.Format("15:04"), tc.hour12, got, w)
		}
	}

	if got := face(at(7, 5, 600), true, false, false, false); got[1][2]&0x0c != 0 {
		t.Error("colon lit in the second half of the second")
	}
	if got := face(at(7, 5, 0), true, false, true, false); got[1][2]&0x02 == 0 {
		t.Error("mic muted icon off")
	}
}

func TestFaceWithoutValidTime(t *testing.T) {
	want := display.Frame{{0x40, 0x40, 0x40, 0x40, 0, 0}, {0, 0, 0x0e, 0, 0, 0}}
	if got := face(time.Date(2015, 1, 1, 0, 0, 9, 7e8, time.UTC), false, true, true, false); got != want {
		t.Errorf("% x, want % x", got, want)
	}
}

func TestTimeValid(t *testing.T) {
	build := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	powerCut := time.Date(2015, 1, 1, 0, 0, 9, 0, time.UTC)
	later := time.Date(2026, 12, 3, 8, 0, 0, 0, time.UTC)
	trustedAtStart := !powerCut.Before(build)
	if trustedAtStart || timeValid(later, build, trustedAtStart) {
		t.Error("a time after a power cut is valid before a sync")
	}
	if !timeValid(later, build, true) || timeValid(powerCut, build, true) {
		t.Error("validity after a sync or a reboot")
	}
}
