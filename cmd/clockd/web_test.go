package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"smart-clock-cfw/internal/settings"
)

// testUI answers requests like the main loop, without hardware.
func testUI(t *testing.T, valid bool) *webUI {
	ui := &webUI{requests: make(chan request)}
	ui.status.Store(&status{Valid: valid, Settings: settings.Defaults()})
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go func() {
		for {
			select {
			case r := <-ui.requests:
				st := *ui.status.Load()
				var problems []string
				if r.change != nil {
					st.Settings, problems = r.change(st.Settings)
				} else if st.Valid {
					problems = []string{"the clock already has a valid time"}
				} else {
					st.Valid = true
				}
				ui.status.Store(&st)
				r.done <- problems
			case <-done:
				return
			}
		}
	}()
	return ui
}

func post(handler http.HandlerFunc, path string, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rw := httptest.NewRecorder()
	handler(rw, r)
	return rw
}

func settingsForm(changes map[string]string) url.Values {
	form := url.Values{}
	for k, v := range settings.Values(settings.Defaults()) {
		form.Set(k, v)
	}
	form.Del("wake_light")
	for k, v := range changes {
		form.Set(k, v)
	}
	return form
}

func TestSettingsPage(t *testing.T) {
	ui := testUI(t, true)
	rw := post(ui.settingsPage, "/settings", settingsForm(map[string]string{"time_format": "12h", "volume": "3", "wake_light": "on"}))
	s := ui.status.Load().Settings
	if rw.Code != 200 || !strings.Contains(rw.Body.String(), "Saved.") || s.TimeFormat != "12h" || s.Volume != 3 || !s.WakeLight {
		t.Errorf("%d %+v\n%s", rw.Code, s, rw.Body)
	}

	rw = post(ui.settingsPage, "/settings", settingsForm(map[string]string{"volume": "30", "time_zone": "Mars/Base"}))
	body := rw.Body.String()
	if rw.Code != 400 || !strings.Contains(body, "volume 30 is outside 1 to 10") || !strings.Contains(body, "unknown time zone Mars/Base") ||
		!strings.Contains(body, `value="Mars/Base"`) || ui.status.Load().Settings.Volume != 3 {
		t.Errorf("%d\n%s", rw.Code, body)
	}

	post(ui.settingsPage, "/settings", settingsForm(nil))
	if ui.status.Load().Settings.WakeLight {
		t.Errorf("an unticked checkbox left wake_light on")
	}
}

func TestAlarmsPage(t *testing.T) {
	ui := testUI(t, true)
	form := url.Values{"slots": {"4"}, "t1": {"06:45"}, "on1": {"on"}, "d1": {"Mon", "Tue", "Wed", "Thu", "Fri"},
		"t2": {"09:30"}, "d2": {"Sat", "Sun"}, "t3": {"07:15"}, "on3": {"on"}, "d3": {"Mon", "Fri"}}
	rw := post(ui.alarmsPage, "/alarms", form)
	want := "06:45 weekdays, on; 09:30 weekend, off; 07:15 mon,fri, on; 07:00 once, off"
	if got := describeAll(ui.status.Load().Settings.Alarms); rw.Code != 200 || got != want {
		t.Errorf("%d %s", rw.Code, got)
	}
	if !strings.Contains(rw.Body.String(), `name="t4" value="07:00"`) {
		t.Errorf("slot 4 missing from the page")
	}

	rw = post(ui.alarmsPage, "/alarms", url.Values{"slots": {"1"}, "t1": {"06:45"}})
	if got := describeAll(ui.status.Load().Settings.Alarms); got != "06:45 once, off" {
		t.Errorf("%s", got)
	}

	rw = post(ui.alarmsPage, "/alarms", url.Values{"slots": {"0"}, "t1": {"25:00"}, "d1": {"Funday"}})
	body := rw.Body.String()
	for _, text := range []string{"alarm 1: alarm time &#34;25:00&#34; is not HH:MM", "alarm 1: &#34;Funday&#34; is not a weekday", "the number of alarms must be 1 to 10"} {
		if !strings.Contains(body, text) {
			t.Errorf("page lacks %s", text)
		}
	}
	if rw.Code != 400 || len(ui.status.Load().Settings.Alarms) != 1 {
		t.Errorf("%d %+v", rw.Code, ui.status.Load().Settings.Alarms)
	}
}

func describeAll(alarms []settings.Alarm) string {
	var all []string
	for _, a := range alarms {
		all = append(all, describe(a))
	}
	return strings.Join(all, "; ")
}

func TestSetTime(t *testing.T) {
	for _, valid := range []bool{false, true} {
		ui := testUI(t, valid)
		rw := post(ui.setTime, "/set-time", url.Values{"unix_ms": {"1796000000000"}})
		refused := strings.Contains(rw.Body.String(), "the clock already has a valid time")
		if refused != valid || (rw.Code == http.StatusBadRequest) != valid || !ui.status.Load().Valid {
			t.Errorf("valid %t: %d\n%s", valid, rw.Code, rw.Body)
		}
	}

	built := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	for _, t0 := range []time.Time{built.Add(-time.Hour), built.AddDate(10, 0, 1), time.UnixMilli(1e18)} {
		if err := setClock(t0, false, built); err == nil || !strings.Contains(err.Error(), "10 years after") {
			t.Errorf("setClock(%s): %v", t0, err)
		}
	}
	if setClock(built.Add(time.Hour), true, built) == nil {
		t.Errorf("setClock accepted a time while valid")
	}
}

func TestStatusPage(t *testing.T) {
	ui := testUI(t, false)
	rw := httptest.NewRecorder()
	ui.statusPage(rw, httptest.NewRequest("GET", "/", nil))
	body := rw.Body.String()
	if !strings.Contains(body, `<dd id="time">not valid`) || !strings.Contains(body, `action="/set-time"`) {
		t.Errorf("%s", body)
	}
}

func TestCrossOriginAndMethods(t *testing.T) {
	ui := testUI(t, true)
	h := ui.handler()
	for _, c := range []struct {
		method, path, origin string
		want                 int
	}{
		{"POST", "/settings", "http://evil.example", http.StatusForbidden},
		{"POST", "/alarms", "http://evil.example", http.StatusForbidden},
		{"POST", "/set-time", "http://evil.example", http.StatusForbidden},
		{"PUT", "/settings", "", http.StatusMethodNotAllowed},
		{"DELETE", "/alarms", "", http.StatusMethodNotAllowed},
		{"GET", "/alarms", "", http.StatusOK},
	} {
		r := httptest.NewRequest(c.method, c.path, strings.NewReader("slots=1&t1=07:00"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, r)
		if rw.Code != c.want {
			t.Errorf("%s %s from %q: %d, want %d", c.method, c.path, c.origin, rw.Code, c.want)
		}
	}
}

func TestCardTitles(t *testing.T) {
	ui := testUI(t, true)
	var settingTitles, statusTitles []string
	for _, c := range settingCards {
		settingTitles = append(settingTitles, c.Title)
	}
	for _, c := range ui.statusCards() {
		statusTitles = append(statusTitles, c.Title)
	}
	for _, page := range []struct {
		handler http.HandlerFunc
		titles  []string
	}{
		{ui.statusPage, statusTitles},
		{ui.settingsPage, settingTitles},
		{ui.alarmsPage, []string{`<label for="on1">Alarm 1</label><input class="switch" type="checkbox" id="on1" name="on1"`}},
	} {
		rw := httptest.NewRecorder()
		page.handler(rw, httptest.NewRequest("GET", "/", nil))
		for _, title := range page.titles {
			if !strings.Contains(rw.Body.String(), `</svg>`+title) {
				t.Errorf("card %q missing", title)
			}
		}
	}
}

func TestReadOnlyCard(t *testing.T) {
	ui := testUI(t, true)
	settingCards[0].ReadOnly = true
	defer func() { settingCards[0].ReadOnly = false }()
	rw := post(ui.settingsPage, "/settings", settingsForm(map[string]string{"time_format": "12h", "volume": "3"}))
	s := ui.status.Load().Settings
	if s.TimeFormat != "24h" || s.Volume != 3 || !strings.Contains(rw.Body.String(), `<fieldset class="card" disabled>`) {
		t.Errorf("%+v\n%s", s, rw.Body)
	}
}

func TestSensorWords(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{signalWord(-45), "excellent"},
		{signalWord(-60), "good"},
		{signalWord(-65), "fair"},
		{signalWord(-71), "bad"},
		{proximityText("12"), "12 (nothing near)"},
		{proximityText("21"), "21 (something near)"},
		{proximityText("unknown"), "unknown"},
		{accelText("x=508;y=-21;z=-107"), "x 508, y -21, z -107 (upright)"},
		{accelText("x= -500;y= 3;z= 40"), "x -500, y 3, z 40 (upside down)"},
		{orientation(20, 467, -60), "on its left side"},
		{orientation(20, -505, -60), "on its right side"},
		{orientation(-30, 10, -510), "on its back"},
		{orientation(-30, 10, 510), "on its face"},
		{orientation(300, 300, 200), "tilted"},
		{accelText("unknown"), "unknown"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}
