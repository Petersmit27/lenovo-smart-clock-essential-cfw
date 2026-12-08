package main

import (
	"fmt"
	"log"
	"math"
	"slices"
	"strings"
	"time"

	"smart-clock-cfw/internal/display"
	"smart-clock-cfw/internal/settings"
	"smart-clock-cfw/internal/weather"
)

const (
	weatherInterval = 15 * time.Minute
	weatherMaxAge   = time.Hour
	windyKmh        = 39 // Beaufort 6, "strong breeze"
)

// weatherInput is what the poller needs from the main loop. It polls at once
// when this changes, and every 15 minutes otherwise.
type weatherInput struct {
	location string
	place    settings.Place
	alertsOn bool
	valid    bool
}

// weatherResult carries one of place, current or alerts, for location.
type weatherResult struct {
	location string
	place    *settings.Place
	current  *weather.Current
	alerts   *weather.Alerts
}

// pollWeather makes no requests while the time is not valid, because HTTPS
// certificates cannot be checked without it.
func pollWeather(inputs <-chan weatherInput, results chan<- weatherResult) {
	var in, polled weatherInput
	var next <-chan time.Time
	for {
		select {
		case in = <-inputs:
			if in == polled {
				continue
			}
		case <-next:
		}
		polled, next = in, nil
		if !in.valid || in.location == "" {
			continue
		}
		next = time.After(weatherInterval)
		if in.place.Query != in.location {
			place, err := weather.Geocode(in.location)
			if err != nil {
				log.Printf("location %q: %v", in.location, err)
				continue
			}
			log.Printf("location %q is %s (%.4f, %.4f, %s, %s)", in.location, place.Name, place.Latitude, place.Longitude, place.Country, place.TimeZone)
			in.place = place
			polled = in
			results <- weatherResult{location: in.location, place: &place}
		}
		if w, err := weather.Fetch(in.place); err != nil {
			log.Printf("weather: %v", err)
		} else {
			log.Printf("weather: %s", describeWeather(w, "C"))
			results <- weatherResult{location: in.location, current: &w}
		}
		if !in.alertsOn || !weather.HasFeed(in.place.Country) {
			continue
		}
		if a, err := weather.FetchAlerts(in.place); err != nil {
			log.Printf("weather alerts: %v", err)
		} else {
			log.Printf("weather alerts: %s", describeAlerts(a, time.UTC))
			results <- weatherResult{location: in.location, alerts: &a}
		}
	}
}

// showWeather leaves the temperature and the icons blank when the data is
// older than weatherMaxAge.
func showWeather(f *display.Frame, w weather.Current, a weather.Alerts, alertsOn bool, unit string, now time.Time) {
	if fresh(w.Received, now) {
		t := w.Celsius
		if unit == "F" {
			t = t*9/5 + 32
		}
		if f.SetTemperature(int(math.Round(t))) == nil {
			f.SetIcon("celsius", unit == "C")
			f.SetIcon("fahrenheit", unit == "F")
		}
		for _, icon := range weatherIcons(w) {
			f.SetIcon(icon, true)
		}
	}
	f.SetIcon("warning", alertsOn && fresh(a.Received, now) && a.ActiveAt(now))
}

func weatherIcons(w weather.Current) []string {
	icons := weather.Icons(w.Code)
	if w.WindKmh >= windyKmh {
		icons = append(icons, "wind")
	}
	return icons
}

func fresh(received, now time.Time) bool {
	return !received.IsZero() && now.Sub(received) < weatherMaxAge
}

func describeWeather(w weather.Current, unit string) string {
	t := fmt.Sprintf("%.1f °C", w.Celsius)
	if unit == "F" {
		t = fmt.Sprintf("%.1f °F", w.Celsius*9/5+32)
	}
	return fmt.Sprintf("%s, WMO code %d, icons %s, wind %.0f km/h", t, w.Code, strings.Join(weatherIcons(w), "+"), w.WindKmh)
}

func describeAlerts(a weather.Alerts, loc *time.Location) string {
	var lines []string
	for _, al := range a.Alerts {
		lines = append(lines, fmt.Sprintf("%s, %s to %s", al.Headline,
			al.Onset.In(loc).Format("Mon 15:04"), al.Expires.In(loc).Format("Mon 15:04 MST")))
	}
	if lines == nil {
		return "none"
	}
	return strings.Join(lines, "; ")
}

// age is how long ago data from source arrived, for the status page.
func age(source string, received, now time.Time) string {
	text := fmt.Sprintf("%s, %s ago", source, now.Sub(received).Round(time.Second))
	if !fresh(received, now) {
		text += ", too old to show"
	}
	return text
}

func (c *alarmClock) weatherResult(r weatherResult) {
	if r.location != c.s.Location {
		return
	}
	switch {
	case r.place != nil:
		c.s.SetPlace(*r.place)
		c.save()
		logSettings(c.s)
	case r.current != nil:
		c.weather = *r.current
	case r.alerts != nil:
		c.alerts = *r.alerts
	}
}

// warningText is the headlines of the warnings that light the warning icon,
// cut to the length of a state in Home Assistant.
func warningText(a weather.Alerts, alertsOn bool, now time.Time) string {
	var headlines []string
	for _, al := range a.Alerts {
		if alertsOn && fresh(a.Received, now) && !now.Before(al.Onset) && now.Before(al.Expires) && !slices.Contains(headlines, al.Headline) {
			headlines = append(headlines, al.Headline)
		}
	}
	if headlines == nil {
		return "none"
	}
	text := []rune(strings.Join(headlines, "; "))
	return string(text[:min(len(text), maxStateText)])
}
