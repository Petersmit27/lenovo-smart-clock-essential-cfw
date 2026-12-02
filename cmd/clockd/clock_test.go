package main

import (
	"testing"
	"time"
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
