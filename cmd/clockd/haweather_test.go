package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"smart-clock-cfw/internal/display"
	"smart-clock-cfw/internal/esphome"
	"smart-clock-cfw/internal/settings"
	"smart-clock-cfw/internal/weather"
)

func haStates(entity string, values map[string]string) map[esphome.Subscription]string {
	states := map[esphome.Subscription]string{}
	for a, v := range values {
		states[esphome.Subscription{EntityID: entity, Attribute: a}] = v
	}
	return states
}

var rainyHome = map[string]string{"": "rainy", "temperature": "-3.4", "temperature_unit": "°C", "wind_speed": "45", "wind_speed_unit": "km/h"}

func TestWeatherFeed(t *testing.T) {
	start := time.Date(2026, 12, 8, 7, 0, 0, 0, time.UTC)
	c := &alarmClock{s: settings.Defaults()}
	c.s.Location, c.s.Country = "Utrecht", "NL"
	c.weather = weather.Current{Celsius: 20, Code: 0, Source: "Open-Meteo", Received: start}
	c.alerts = weather.Alerts{Source: "MeteoAlarm", Received: start}
	c.s.WeatherEntity, c.s.AlertEntity = "weather.home", "binary_sensor.storm"
	shown := func(now time.Time) display.Frame {
		var f display.Frame
		w, a, alertsOn := c.shownWeather(now)
		showWeather(&f, w, a, alertsOn, "C", now)
		return f
	}
	frame := func(temp int, icons ...string) display.Frame {
		var f display.Frame
		if icons[0] == "celsius" {
			f.SetTemperature(temp)
		}
		for _, icon := range icons {
			f.SetIcon(icon, true)
		}
		return f
	}
	blank := display.Frame{}
	type step struct {
		name      string
		at        time.Duration
		states    map[esphome.Subscription]string
		live      bool
		want      display.Frame
		openMeteo bool
	}
	states := haStates("weather.home", rainyHome)
	states[esphome.Subscription{EntityID: "binary_sensor.storm"}] = "on"
	unavailable := haStates("weather.home", map[string]string{"": "unavailable"})
	unavailable[esphome.Subscription{EntityID: "binary_sensor.storm"}] = "unavailable"
	for _, s := range []step{
		{"entity set, Home Assistant not connected", 0, nil, false, blank, true},
		{"connected, nothing sent yet", 10 * time.Second, nil, true, blank, true},
		{"weather and a warning", 11 * time.Second, states, true, frame(-3, "celsius", "rain", "wind", "warning"), false},
		{"still connected an hour later", time.Hour + 11*time.Second, states, true, frame(-3, "celsius", "rain", "wind", "warning"), false},
		{"disconnected", time.Hour + 20*time.Second, nil, false, frame(-3, "celsius", "rain", "wind", "warning"), false},
		{"59 minutes later", 2*time.Hour + 10*time.Second, nil, false, frame(-3, "celsius", "rain", "wind", "warning"), false},
		{"an hour later", 2*time.Hour + 11*time.Second, nil, false, blank, true},
		{"back, unavailable", 2*time.Hour + 20*time.Second, unavailable, true, blank, true},
		{"back with weather", 2*time.Hour + 30*time.Second, states, true, frame(-3, "celsius", "rain", "wind", "warning"), false},
		{"unavailable for 59 minutes", 3*time.Hour + 29*time.Second, unavailable, true, frame(-3, "celsius", "rain", "wind", "warning"), false},
		{"unavailable for an hour", 3*time.Hour + 30*time.Second, unavailable, true, blank, true},
	} {
		now := start.Add(s.at)
		if s.openMeteo {
			c.weather = weather.Current{Celsius: 20, Code: 0, Source: "Open-Meteo", Received: now}
			c.alerts = weather.Alerts{Source: "MeteoAlarm", Received: now}
			s.want = frame(20, "celsius", "sun")
		}
		c.updateFeeds(s.states, s.live, now)
		if got := shown(now); got != s.want {
			t.Errorf("%s: % x, want % x", s.name, got[1], s.want[1])
		}
		if c.haWeather.active(now) == s.openMeteo || c.haAlerts.active(now) == s.openMeteo {
			t.Errorf("%s: Home Assistant active %t, %t", s.name, c.haWeather.active(now), c.haAlerts.active(now))
		}
	}

	now := start.Add(4 * time.Hour)
	c.s.WeatherEntity, c.s.AlertEntity = "", ""
	c.updateFeeds(states, true, now)
	c.weather.Received, c.alerts.Received = now, now
	if got := shown(now); got != frame(20, "celsius", "sun") || c.haWeather.active(now) || c.haAlerts.active(now) {
		t.Errorf("entities cleared: % x", got[1])
	}
	c.s.WeatherEntity = "weather.other"
	c.updateFeeds(states, true, now)
	if got := shown(now); got != frame(20, "celsius", "sun") || c.haWeather.active(now) {
		t.Errorf("another entity, nothing from it yet: % x", got[1])
	}
}

func TestWeatherFromHomeAssistant(t *testing.T) {
	now := time.Date(2026, 12, 8, 7, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name   string
		values map[string]string
		unit   string
		temp   int
		icons  []string
	}{
		{"fahrenheit shown in celsius", map[string]string{"": "sunny", "temperature": "23", "temperature_unit": "°F"}, "C", -5, []string{"sun"}},
		{"celsius shown in fahrenheit", map[string]string{"": "snowy-rainy", "temperature": "40", "temperature_unit": "°C"}, "F", 104, []string{"snow", "rain"}},
		{"three digits", map[string]string{"": "sunny", "temperature": "105", "temperature_unit": "°F"}, "F", 105, []string{"sun"}},
		{"windy-variant and strong wind", map[string]string{"": "windy-variant", "temperature": "5", "temperature_unit": "°C", "wind_speed": "12", "wind_speed_unit": "m/s"}, "C", 5, []string{"cloudy", "wind"}},
		{"no temperature", map[string]string{"": "fog"}, "C", 0, []string{"fog"}},
		{"exceptional", map[string]string{"": "exceptional", "temperature": "1", "temperature_unit": "°C"}, "C", 1, nil},
	} {
		f := haFeed{entity: "weather.home", values: c.values, vouched: now}
		var got, want display.Frame
		showWeather(&got, f.weather(), weather.Alerts{}, false, c.unit, now)
		if _, ok := c.values["temperature"]; ok {
			want.SetTemperature(c.temp)
			want.SetIcon(map[string]string{"C": "celsius", "F": "fahrenheit"}[c.unit], true)
		}
		for _, icon := range c.icons {
			want.SetIcon(icon, true)
		}
		if got != want {
			t.Errorf("%s: % x, want % x", c.name, got[1], want[1])
		}
	}
}

func TestAlertFeed(t *testing.T) {
	now := time.Date(2026, 12, 8, 7, 0, 0, 0, time.UTC)
	for state, want := range map[string]string{"on": "binary_sensor.storm is on", "off": "none", "Yellow wind warning": "Yellow wind warning", "0": "none"} {
		f := haFeed{entity: "binary_sensor.storm", values: map[string]string{"": state}, vouched: now}
		if got := warningText(f.alerts(), true, now); got != want {
			t.Errorf("%s: %q, want %q", state, got, want)
		}
		if got := warningText(f.alerts(), true, now.Add(weatherMaxAge)); got != "none" {
			t.Errorf("%s an hour old: %q", state, got)
		}
	}
}

func TestStateFloodChangesNothingWithoutAChange(t *testing.T) {
	now := time.Date(2026, 12, 8, 7, 0, 0, 0, time.UTC)
	var f haFeed
	states := haStates("weather.home", rainyHome)
	if f.update("weather.home", weather.HomeAssistantAttributes, states, true, now); f.changed != now {
		t.Fatal("the first values are no change")
	}
	if f.update("weather.home", weather.HomeAssistantAttributes, haStates("weather.home", rainyHome), true, now.Add(time.Second)) || f.changed != now || f.vouched != now.Add(time.Second) {
		t.Error("equal values counted as a change")
	}
}

func TestFeedWithoutTheEntityOrAnAttribute(t *testing.T) {
	start := time.Date(2026, 12, 8, 7, 0, 0, 0, time.UTC)
	var f haFeed
	for at := time.Duration(0); at <= time.Hour; at += time.Minute {
		f.update("weather.missing", weather.HomeAssistantAttributes, haStates("weather.other", rainyHome), true, start.Add(at))
	}
	if f.active(start.Add(time.Hour)) || f.values != nil {
		t.Error("an entity Home Assistant never sent kept Open-Meteo away for more than an hour")
	}
	noTemperature := haStates("weather.home", map[string]string{"": "fog", "temperature": "None"})
	f.update("weather.home", weather.HomeAssistantAttributes, noTemperature, true, start)
	f.update("weather.home", weather.HomeAssistantAttributes, noTemperature, true, start.Add(2*time.Hour))
	var got display.Frame
	w := f.weather()
	showWeather(&got, w, weather.Alerts{}, false, "C", start.Add(2*time.Hour))
	var want display.Frame
	want.SetIcon("fog", true)
	if !f.active(start.Add(2*time.Hour)) || got != want {
		t.Errorf("a known condition without a temperature: active %t, % x", f.active(start.Add(2*time.Hour)), got[1])
	}
}

func TestWeatherSettingsOnTheHomeAssistantPage(t *testing.T) {
	ui := testUI(t, true)
	ui.ha, _, _ = newTestHomeAssistant(t)
	h := ui.handler()
	cookie := loginCookie(t, ui)
	body := serve(h, "GET", "/homeassistant", nil, cookie).Body.String()
	if !strings.Contains(body, `action="/homeassistant/weather"`) || !strings.Contains(body, `id="weather_entity" name="weather_entity" value=""`) {
		t.Errorf("%s", body)
	}
	rw := serve(h, "POST", "/homeassistant/weather", url.Values{"weather_entity": {" Weather.Home "}, "alert_entity": {"binary_sensor.storm"}}, cookie)
	if s := ui.status.Load().Settings; rw.Code != http.StatusSeeOther || s.WeatherEntity != "weather.home" || s.AlertEntity != "binary_sensor.storm" {
		t.Errorf("save: %d %q %q", rw.Code, s.WeatherEntity, s.AlertEntity)
	}
	rw = serve(h, "POST", "/homeassistant/weather", url.Values{"weather_entity": {"sensor.x"}, "alert_entity": {`"><script>`}}, cookie)
	body = rw.Body.String()
	if s := ui.status.Load().Settings; rw.Code != http.StatusBadRequest || s.WeatherEntity != "weather.home" || !strings.Contains(body, "weather_entity &#34;sensor.x&#34; is not") ||
		!strings.Contains(body, `value="&#34;&gt;&lt;script&gt;"`) || strings.Contains(body, "<script>") {
		t.Errorf("refused: %d\n%s", rw.Code, body)
	}
	rw = serve(h, "POST", "/homeassistant/weather", url.Values{"alert_entity": {"sensor.luna_weather_warning"}}, cookie)
	if !strings.Contains(rw.Body.String(), "this clock&#39;s own Weather warning") {
		t.Errorf("own entity: %d\n%s", rw.Code, rw.Body.String())
	}
}

func TestFeedNote(t *testing.T) {
	now := time.Date(2026, 12, 8, 7, 0, 0, 0, time.UTC)
	s := settings.Defaults()
	s.Zone = time.UTC
	for _, c := range []struct {
		f    haFeed
		want string
	}{
		{haFeed{entity: "weather.home"}, "Waiting for Home Assistant (Home Assistant is not connected); Open-Meteo is used until it sends."},
		{haFeed{entity: "weather.home", live: true}, "Waiting for Home Assistant (Home Assistant sent nothing for weather.home: check that the entity exists); Open-Meteo is used until it sends."},
		{haFeed{entity: "weather.home", vouched: now, changed: now.Add(-time.Minute), live: true, got: true, state: "rainy", values: rainyHome}, "From Home Assistant, last change at 06:59."},
		{haFeed{entity: "weather.home", vouched: now.Add(-time.Minute), changed: now.Add(-time.Hour), live: true, got: true, state: "unavailable", values: rainyHome}, "From Home Assistant, last change at 06:00. weather.home is unavailable; the last values are shown until 07:59."},
		{haFeed{entity: "weather.home", vouched: now.Add(-time.Hour), values: rainyHome}, "Home Assistant has given nothing for an hour (Home Assistant is not connected), so Open-Meteo is used until it does."},
	} {
		if got := feedNote(c.f, "Open-Meteo", s, now); got != c.want {
			t.Errorf("%s\nwant %s", got, c.want)
		}
	}
}
