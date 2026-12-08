package main

import (
	"strings"
	"testing"
	"time"

	"smart-clock-cfw/internal/display"
	"smart-clock-cfw/internal/settings"
	"smart-clock-cfw/internal/weather"
)

func TestShowWeather(t *testing.T) {
	now := time.Date(2026, 12, 2, 7, 0, 0, 0, time.UTC)
	frame := func(temp int, unit string, icons ...string) display.Frame {
		var f display.Frame
		if unit != "" {
			f.SetTemperature(temp)
			f.SetIcon(unit, true)
		}
		for _, icon := range icons {
			f.SetIcon(icon, true)
		}
		return f
	}
	current := func(celsius float64, code int, wind float64, age time.Duration) weather.Current {
		return weather.Current{Celsius: celsius, Code: code, WindKmh: wind, Received: now.Add(-age)}
	}
	for _, tc := range []struct {
		name string
		w    weather.Current
		unit string
		want display.Frame
	}{
		{"mild", current(12.4, 3, 10, time.Minute), "C", frame(12, "celsius", "cloudy")},
		{"negative", current(-7.5, 71, 0, time.Minute), "C", frame(-8, "celsius", "snow")},
		{"rounds to zero", current(-0.4, 0, 0, time.Minute), "C", frame(0, "celsius", "sun")},
		{"three digits", current(40, 1, 39, time.Minute), "F", frame(104, "fahrenheit", "sun", "wind")},
		{"negative fahrenheit", current(-30, 45, 38.9, time.Minute), "F", frame(-22, "fahrenheit", "fog")},
		{"out of range", current(95, 95, 0, time.Minute), "F", frame(0, "", "thunderstorm")},
		{"too old", current(12, 61, 50, time.Hour), "C", frame(0, "")},
		{"no data", weather.Current{}, "C", frame(0, "")},
	} {
		var f display.Frame
		showWeather(&f, tc.w, weather.Alerts{}, true, tc.unit, now)
		if f != tc.want {
			t.Errorf("%s: % x, want % x", tc.name, f[1], tc.want[1])
		}
	}
}

func TestWarningIcon(t *testing.T) {
	now := time.Date(2026, 12, 2, 7, 0, 0, 0, time.UTC)
	alert := weather.Alert{Level: "yellow", Onset: now.Add(-time.Hour), Expires: now.Add(time.Hour)}
	for _, tc := range []struct {
		name     string
		a        weather.Alerts
		alertsOn bool
		want     bool
	}{
		{"active", weather.Alerts{Alerts: []weather.Alert{alert}, Received: now.Add(-time.Minute)}, true, true},
		{"switched off", weather.Alerts{Alerts: []weather.Alert{alert}, Received: now.Add(-time.Minute)}, false, false},
		{"too old", weather.Alerts{Alerts: []weather.Alert{alert}, Received: now.Add(-time.Hour)}, true, false},
		{"not yet", weather.Alerts{Alerts: []weather.Alert{{Onset: now.Add(time.Minute), Expires: now.Add(time.Hour)}}, Received: now}, true, false},
		{"none", weather.Alerts{Received: now}, true, false},
	} {
		var f, want display.Frame
		want.SetIcon("warning", tc.want)
		showWeather(&f, weather.Current{}, tc.a, tc.alertsOn, "C", now)
		if f != want {
			t.Errorf("%s: warning icon %t", tc.name, !tc.want)
		}
	}
}

func TestLocationText(t *testing.T) {
	s := settings.Defaults()
	s.Location = "Bergen, NL"
	s.Place = settings.Place{Query: "Utrecht", Name: "Utrecht, The Netherlands", TimeZone: "Europe/Amsterdam"}
	if got := locationText(s); !strings.HasPrefix(got, `"Bergen, NL" is being looked up, or was not found. Still in use: Utrecht`) {
		t.Error(got)
	}
	s.Location = "Utrecht"
	if got := locationText(s); !strings.HasPrefix(got, "Found: Utrecht") {
		t.Error(got)
	}
}

func TestWarningText(t *testing.T) {
	now := time.Date(2026, 12, 2, 7, 0, 0, 0, time.UTC)
	alert := func(headline string, from, to time.Duration) weather.Alert {
		return weather.Alert{Headline: headline, Onset: now.Add(from), Expires: now.Add(to)}
	}
	a := weather.Alerts{Received: now.Add(-time.Minute), Alerts: []weather.Alert{
		alert("Wind", -time.Hour, time.Hour), alert("Ice", time.Hour, 2*time.Hour), alert("Wind", -time.Hour, 3*time.Hour), alert("Fog", -2*time.Hour, 0),
		alert("Rain", 0, time.Hour)}}
	for _, tc := range []struct {
		name     string
		a        weather.Alerts
		alertsOn bool
		want     string
	}{
		{"in force now", a, true, "Wind; Rain"},
		{"alerts off", a, false, "none"},
		{"old data", weather.Alerts{Received: now.Add(-weatherMaxAge), Alerts: a.Alerts}, true, "none"},
		{"long", weather.Alerts{Received: now, Alerts: []weather.Alert{alert(strings.Repeat("é", 300), 0, time.Hour)}}, true, strings.Repeat("é", 255)},
	} {
		if got := warningText(tc.a, tc.alertsOn, now); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
