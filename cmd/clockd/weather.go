package main

import (
	"fmt"
	"log"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"smart-clock-cfw/internal/display"
	"smart-clock-cfw/internal/esphome"
	"smart-clock-cfw/internal/settings"
	"smart-clock-cfw/internal/weather"
)

const (
	weatherInterval   = 15 * time.Minute
	weatherMaxAge     = time.Hour
	windyKmh          = 39 // Beaufort 6, "strong breeze"
	fromHomeAssistant = "Home Assistant"
)

// weatherInput is what the poller needs from the main loop. It polls at once
// when this changes, and every 15 minutes otherwise. While Home Assistant
// supplies the weather or the warnings, it leaves Open-Meteo or MeteoAlarm
// alone.
type weatherInput struct {
	location  string
	place     settings.Place
	alertsOn  bool
	valid     bool
	haWeather bool
	haAlerts  bool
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
		if !in.haWeather {
			if w, err := weather.Fetch(in.place); err != nil {
				log.Printf("weather: %v", err)
			} else {
				log.Printf("weather: %s", describeWeather(w, "C"))
				results <- weatherResult{location: in.location, current: &w}
			}
		}
		if !in.alertsOn || in.haAlerts || !weather.HasFeed(in.place.Country) {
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
	if fresh(w.Received, now) && !math.IsNaN(w.Celsius) {
		t := w.Celsius
		if unit == "F" {
			t = t*9/5 + 32
		}
		if f.SetTemperature(int(math.Round(t))) == nil {
			f.SetIcon("celsius", unit == "C")
			f.SetIcon("fahrenheit", unit == "F")
		}
	}
	if fresh(w.Received, now) {
		for _, icon := range weatherIcons(w) {
			f.SetIcon(icon, true)
		}
	}
	f.SetIcon("warning", alertsOn && fresh(a.Received, now) && a.ActiveAt(now))
}

func weatherIcons(w weather.Current) []string {
	icons := weather.Icons(w.Code)
	if w.Source == fromHomeAssistant {
		icons = slices.Clone(weather.ConditionIcons(w.Condition))
	}
	if w.WindKmh >= windyKmh && !slices.Contains(icons, "wind") {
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
	if math.IsNaN(w.Celsius) {
		t = "no temperature"
	}
	what := fmt.Sprintf("WMO code %d", w.Code)
	if w.Source == fromHomeAssistant {
		what = "condition " + w.Condition
	}
	wind := fmt.Sprintf("wind %.0f km/h", w.WindKmh)
	if math.IsNaN(w.WindKmh) {
		wind = "no wind speed"
	}
	return fmt.Sprintf("%s, %s, icons %s, %s", t, what, strings.Join(weatherIcons(w), "+"), wind)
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

// haFeed is what Home Assistant gives for one entity. vouched is the last
// time a session with Home Assistant was open and the entity had a known
// state, zero before the first; values are the state and attributes of
// that time, and changed when they last changed.
type haFeed struct {
	entity  string
	values  map[string]string
	vouched time.Time
	changed time.Time
	live    bool
	state   string
	got     bool
}

// update reports whether the values changed.
func (f *haFeed) update(entity string, attributes []string, states map[esphome.Subscription]string, live bool, now time.Time) bool {
	if entity != f.entity {
		*f = haFeed{entity: entity}
	}
	f.live = live
	f.state, f.got = states[esphome.Subscription{EntityID: entity}]
	if entity == "" || !live || !f.got || !weather.Known(f.state) {
		return false
	}
	values := map[string]string{}
	for _, a := range attributes {
		if v, ok := states[esphome.Subscription{EntityID: entity, Attribute: a}]; ok {
			values[a] = v
		}
	}
	changed := !maps.Equal(values, f.values)
	if changed {
		f.changed = now
	}
	f.values, f.vouched = values, now
	return changed
}

// active: Home Assistant replaces the other source from the first values
// it gives until an hour after it last vouched for them. Before that, at a
// start or with a new entity, the other source goes on.
func (f haFeed) active(now time.Time) bool {
	return f.entity != "" && fresh(f.vouched, now)
}

func (f haFeed) weather() weather.Current {
	if f.values == nil {
		return weather.Current{}
	}
	w := weather.FromHomeAssistant(f.values)
	w.Source, w.Received = fromHomeAssistant, f.vouched
	return w
}

// alerts gives the warning without a start, ending when the values become
// too old to show.
func (f haFeed) alerts() weather.Alerts {
	if f.values == nil {
		return weather.Alerts{}
	}
	a := weather.Alerts{Source: fromHomeAssistant, Received: f.vouched}
	if text, on := weather.AlertFromHomeAssistant(f.entity, f.values[""]); on {
		a.Alerts = []weather.Alert{{Headline: text, Expires: f.vouched.Add(weatherMaxAge)}}
	}
	return a
}

// shownWeather is the weather and the warnings the clock shows, and whether
// the warnings count.
func (c *alarmClock) shownWeather(now time.Time) (weather.Current, weather.Alerts, bool) {
	w, a, alertsOn := c.weather, c.alerts, c.s.AlertsOn()
	if c.haWeather.active(now) {
		w = c.haWeather.weather()
	}
	if c.haAlerts.active(now) {
		a, alertsOn = c.haAlerts.alerts(), true
	}
	return w, a, alertsOn
}

// updateFeeds reads what Home Assistant sent for the two entities.
func (c *alarmClock) updateFeeds(states map[esphome.Subscription]string, live bool, now time.Time) {
	if c.haWeather.update(c.s.WeatherEntity, weather.HomeAssistantAttributes, states, live, now) {
		log.Printf("weather from %s: %s", c.s.WeatherEntity, describeWeather(c.haWeather.weather(), "C"))
	}
	if c.haAlerts.update(c.s.AlertEntity, []string{""}, states, live, now) {
		log.Printf("weather alerts from %s: %s", c.s.AlertEntity, warningText(c.haAlerts.alerts(), true, now))
	}
}

// logSources logs when Home Assistant takes over from Open-Meteo or
// MeteoAlarm, or gives them back.
func logSources(in, old weatherInput, s settings.Settings) {
	if in.haWeather != old.haWeather && in.haWeather {
		log.Printf("weather: from Home Assistant's %s, Open-Meteo is not asked", s.WeatherEntity)
	} else if in.haWeather != old.haWeather && s.WeatherEntity != "" {
		log.Printf("weather: no values from Home Assistant's %s, Open-Meteo is asked", s.WeatherEntity)
	}
	if in.haAlerts != old.haAlerts && in.haAlerts {
		log.Printf("weather alerts: from Home Assistant's %s, MeteoAlarm is not asked", s.AlertEntity)
	} else if in.haAlerts != old.haAlerts && s.AlertEntity != "" {
		log.Printf("weather alerts: no values from Home Assistant's %s, MeteoAlarm is asked", s.AlertEntity)
	}
}

// feedNote says where the weather or the warnings come from now, for the
// web UI. other is the source used without Home Assistant.
func feedNote(f haFeed, other string, s settings.Settings, now time.Time) string {
	why := ""
	switch {
	case !f.live:
		why = "Home Assistant is not connected"
	case !f.got:
		why = "Home Assistant sent nothing for " + f.entity + ": check that the entity exists"
	case f.state == "None":
		why = f.entity + " no longer exists in Home Assistant"
	case !weather.Known(f.state):
		why = f.entity + " is " + f.state
	}
	until := clockTime(f.vouched.Add(weatherMaxAge), s)
	switch {
	case f.values == nil:
		return fmt.Sprintf("Waiting for Home Assistant (%s); %s is used until it sends.", why, other)
	case !f.active(now):
		return fmt.Sprintf("Home Assistant has given nothing for an hour (%s), so %s is used until it does.", why, other)
	case why != "":
		return fmt.Sprintf("From Home Assistant, last change at %s. %s; the last values are shown until %s.", clockTime(f.changed, s), why, until)
	}
	return fmt.Sprintf("From Home Assistant, last change at %s.", clockTime(f.changed, s))
}

// feedNotes says where the weather and the warnings come from, when
// Home Assistant supplies them.
func feedNotes(st *status, now time.Time) (weatherNote, alertNote string) {
	s := st.Settings
	if f := st.WeatherFeed; f.entity != "" {
		other := "nothing (no location is set)"
		if s.Location != "" {
			other = "Open-Meteo"
		}
		weatherNote = feedNote(f, other, s, now)
	}
	if f := st.AlertFeed; f.entity != "" {
		other := "nothing (weather alerts are off for the location)"
		if s.Location != "" && s.AlertsOn() && weather.HasFeed(s.Country) {
			other = "MeteoAlarm"
		}
		alertNote = feedNote(f, other, s, now)
	}
	return weatherNote, alertNote
}

func clockTime(t time.Time, s settings.Settings) string {
	if s.TimeFormat == "12h" {
		return t.In(s.Zone).Format("3:04 PM")
	}
	return t.In(s.Zone).Format("15:04")
}
