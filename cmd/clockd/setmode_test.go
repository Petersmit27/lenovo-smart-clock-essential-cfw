package main

import (
	"testing"
	"time"

	"smart-clock-cfw/internal/buttons"
	"smart-clock-cfw/internal/settings"
)

func TestSetMode(t *testing.T) {
	start := time.Date(2026, 12, 4, 22, 0, 0, 0, time.UTC)
	short := func(k buttons.Key) buttons.Press { return buttons.Press{Key: k, Kind: buttons.Short} }
	m := &setMode{time: 7 * 60, repeat: settings.Once, lastPress: start}

	for i, k := range []buttons.Key{buttons.Plus, buttons.Play, buttons.Minus, buttons.Minus, buttons.Play, buttons.Plus} {
		if done, _ := m.press(short(k), start.Add(time.Duration(i)*time.Second)); done {
			t.Fatalf("set mode ended at press %d", i)
		}
	}
	if m.time != 8*60+58 || m.repeat != settings.Weekdays {
		t.Errorf("set to %v %v, want 08:58 weekdays", m.time, m.repeat)
	}
	if done, save := m.press(buttons.Press{Key: buttons.Play, Kind: buttons.Long}, start); done || save {
		t.Error("a long press of play confirmed")
	}
	if done, save := m.press(short(buttons.Play), start); !done || !save {
		t.Error("play in the third step did not save")
	}

	m = &setMode{time: 23*60 + 59, repeat: settings.Days(1 << time.Monday), lastPress: start}
	m.press(short(buttons.Plus), start)
	m.press(short(buttons.Play), start)
	m.press(short(buttons.Plus), start)
	m.press(short(buttons.Play), start)
	if m.time != 0 {
		t.Errorf("23:59 plus an hour and a minute is %v", m.time)
	}
	if m.repeat != settings.Days(1<<time.Monday) {
		t.Error("the custom days changed without a press in the third step")
	}
	m.press(short(buttons.Minus), start)
	if m.repeat != settings.Weekend {
		t.Errorf("minus from custom days gives %v", m.repeat)
	}
	if done, save := m.press(short(buttons.Alarm), start); !done || save {
		t.Error("alarm did not leave without saving")
	}

	if m.expired(start.Add(29*time.Second)) || !m.expired(start.Add(30*time.Second)) {
		t.Error("set mode does not end after 30 s without a press")
	}
}

func TestSetModeFrame(t *testing.T) {
	m := &setMode{time: 7*60 + 5, repeat: settings.Once}
	evening := time.Date(2026, 12, 4, 22, 0, 0, 0, time.UTC)
	on, off := evening, evening.Add(600*time.Millisecond)
	want := clockFrame("0705", 7, false)
	want.SetIcon("saturday", true)
	if got := m.frame(on, time.UTC, false); got != want {
		t.Errorf("hours step, first half second: % x, want % x", got, want)
	}
	blank := clockFrame("  05", 7, false)
	blank.SetIcon("saturday", true)
	if got := m.frame(off, time.UTC, false); got != blank {
		t.Errorf("hours step, second half second: % x, want % x", got, blank)
	}
	m.step, m.repeat = 2, settings.Weekend
	got := m.frame(on, time.UTC, false)
	if got[1][5] != 0x41 {
		t.Errorf("weekend shows weekday icons %07b", got[1][5])
	}
	if got := m.frame(off, time.UTC, false); got[1][5] != 0 {
		t.Errorf("weekday icons do not blink in the repeat step")
	}
}
