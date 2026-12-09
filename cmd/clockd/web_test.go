package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"smart-clock-cfw/internal/settings"
	"smart-clock-cfw/internal/wifi"
)

// testUI answers requests like the main loop, without hardware.
func testUI(t *testing.T, valid bool) *webUI {
	ui := &webUI{requests: make(chan request), login: loadLogin(filepath.Join(t.TempDir(), "sessions.json")), scan: func() []wifi.Network { return []wifi.Network{{SSID: "Home net", Signal: -55}} }}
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

// loginCookie logs in with the code on the display, as a browser would.
func loginCookie(t *testing.T, ui *webUI) *http.Cookie {
	t.Helper()
	now := time.Now()
	ui.login.show(now, false, false)
	code, _ := ui.login.showing(now, false, false)
	id, message := ui.login.guess(code, now, false, false, "test")
	if id == "" {
		t.Fatal(message)
	}
	return &http.Cookie{Name: sessionCookie, Value: id}
}

// serve sends a request through the whole handler, with the form as the
// body of a POST, and the cookie and headers given.
func serve(h http.Handler, method, path string, form url.Values, cookie *http.Cookie, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, r)
	return rw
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
	form.Del("developer_access")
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

func TestDeveloperAccessForm(t *testing.T) {
	ui := testUI(t, true)
	h := ui.handler()
	cookie := loginCookie(t, ui)
	rw := serve(h, "GET", "/settings", nil, cookie)
	if body := rw.Body.String(); !strings.Contains(body, `</svg>Developer access</h2>`) || !strings.Contains(body, `<input class="switch" type="checkbox" id="developer_access" name="developer_access">`) {
		t.Errorf("the settings page:\n%s", body)
	}
	rw = serve(h, "POST", "/settings", settingsForm(map[string]string{"developer_access": "on"}), cookie)
	if s := ui.status.Load().Settings; rw.Code != 200 || !s.DeveloperAccess || !strings.Contains(rw.Body.String(), `name="developer_access" checked>`) {
		t.Errorf("switched on: %d %+v", rw.Code, s)
	}
	if rw := serve(h, "GET", "/", nil, cookie); !strings.Contains(rw.Body.String(), `<dd id="access">on: adb and SSH open on the network</dd>`) {
		t.Errorf("the status page:\n%s", rw.Body)
	}
	rw = serve(h, "POST", "/settings", settingsForm(nil), cookie)
	if s := ui.status.Load().Settings; rw.Code != 200 || s.DeveloperAccess {
		t.Errorf("switched off: %d %+v", rw.Code, s)
	}
	if rw := serve(h, "GET", "/status.json", nil, cookie); !strings.Contains(rw.Body.String(), `"access":"off: adb over USB only"`) {
		t.Errorf("status.json:\n%s", rw.Body)
	}
}

func TestAlarmsPage(t *testing.T) {
	ui := testUI(t, true)
	form := url.Values{"slots": {"4"}, "t1": {"06:45"}, "on1": {"on"}, "d1": {"Mon", "Tue", "Wed", "Thu", "Fri"},
		"t2": {"09:30"}, "d2": {"Sat", "Sun"}, "t3": {"07:15"}, "on3": {"on"}, "s3": {"on"}, "d3": {"Mon", "Fri"}}
	rw := post(ui.alarmsPage, "/alarms", form)
	want := "06:45 weekdays, on; 09:30 weekend, off; 07:15 mon,fri, on, silent; 07:00 once, off"
	if got := describeAll(ui.status.Load().Settings.Alarms); rw.Code != 200 || got != want {
		t.Errorf("%d %s", rw.Code, got)
	}
	if !strings.Contains(rw.Body.String(), `name="t4" value="07:00"`) {
		t.Errorf("slot 4 missing from the page")
	}
	if body := rw.Body.String(); !strings.Contains(body, `id="s3" name="s3" checked>`) || !strings.Contains(body, `id="s2" name="s2">`) {
		t.Errorf("the silent switches do not show the settings:\n%s", body)
	}

	rw = post(ui.alarmsPage, "/alarms", url.Values{"slots": {"1"}, "t1": {"06:45"}})
	if got := describeAll(ui.status.Load().Settings.Alarms); got != "06:45 once, off" {
		t.Errorf("%s", got)
	}

	rw = post(ui.alarmsPage, "/alarms", url.Values{"slots": {"0"}, "t1": {"25:00"}, "d1": {"Funday"}})
	body := rw.Body.String()
	for _, text := range []string{"alarm 1: alarm time &#34;25:00&#34; is not HH:MM", "alarm 1: &#34;Funday&#34; is not a weekday", "the number of alarms must be 1 to 10",
		`name="t1" value="25:00"`, `id="slots" name="slots" value="0"`} {
		if !strings.Contains(body, text) {
			t.Errorf("page lacks %s", text)
		}
	}
	if rw.Code != 400 || len(ui.status.Load().Settings.Alarms) != 1 {
		t.Errorf("%d %+v", rw.Code, ui.status.Load().Settings.Alarms)
	}
}

func TestSettingsSaveKeepsClockChanges(t *testing.T) {
	ui := testUI(t, true)
	base, _ := json.Marshal(settings.Values(ui.status.Load().Settings))
	st := *ui.status.Load()
	st.Settings.Volume = 7
	ui.status.Store(&st)
	form := settingsForm(map[string]string{"time_format": "12h"})
	form.Set("base", string(base))
	rw := post(ui.settingsPage, "/settings", form)
	s := ui.status.Load().Settings
	if rw.Code != 200 || s.Volume != 7 || s.TimeFormat != "12h" {
		t.Errorf("the button change to volume 7 did not survive: %d %+v", rw.Code, s)
	}
	if strings.Contains(rw.Body.String(), "Changed at the clock") {
		t.Errorf("a stale note:\n%s", rw.Body)
	}

	// a rejected form carries the posted base along, so a retry with the same
	// base does not resurrect the user's own edits over the clock's values
	form = settingsForm(map[string]string{"volume": "30"})
	form.Set("base", string(base))
	rw = post(ui.settingsPage, "/settings", form)
	if rw.Code != 400 || !strings.Contains(rw.Body.String(), `name="base" value="`+strings.ReplaceAll(string(base), `"`, `&#34;`)) {
		t.Errorf("the base was not carried along: %d\n%s", rw.Code, rw.Body)
	}
	form = settingsForm(map[string]string{"volume": "3"})
	form.Set("base", string(base))
	rw = post(ui.settingsPage, "/settings", form)
	if s := ui.status.Load().Settings; rw.Code != 200 || s.Volume != 3 {
		t.Errorf("the user's edit did not win: %d %+v", rw.Code, s)
	}
}

func TestAlarmsSaveKeepsClockChanges(t *testing.T) {
	ui := testUI(t, true)
	base, _ := json.Marshal(alarmBaseOf(ui.status.Load().Settings.Alarms))
	st := *ui.status.Load()
	st.Settings.Alarms[0] = settings.Alarm{Time: 6*60 + 30, Repeat: settings.Weekdays, Enabled: true}
	st.Settings.Alarms[1].Silent = true
	ui.status.Store(&st)
	form := url.Values{"slots": {"3"}, "t1": {"07:00"}, "t2": {"07:00"}, "t3": {"07:00"}}
	form.Set("base", string(base))
	rw := post(ui.alarmsPage, "/alarms", form)
	if rw.Code != 200 || describeAll(ui.status.Load().Settings.Alarms) != "06:30 weekdays, on; 07:00 once, off, silent; 07:00 once, off" {
		t.Errorf("the set-mode change to slot 1 did not survive: %d %s", rw.Code, describeAll(ui.status.Load().Settings.Alarms))
	}
	form = url.Values{"slots": {"3"}, "t1": {"08:15"}, "on1": {"on"}, "d1": {"Sat"}, "t2": {"07:00"}, "t3": {"07:00"}}
	form.Set("base", string(base))
	rw = post(ui.alarmsPage, "/alarms", form)
	if rw.Code != 200 || describeAll(ui.status.Load().Settings.Alarms) != "08:15 sat, on; 07:00 once, off, silent; 07:00 once, off" {
		t.Errorf("the user's edit of slot 1 did not win: %d %s", rw.Code, describeAll(ui.status.Load().Settings.Alarms))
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
	cookie := loginCookie(t, ui)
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
		r.AddCookie(cookie)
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

func TestLoginRequired(t *testing.T) {
	ui := testUI(t, true)
	h := ui.handler()
	for _, c := range []struct {
		method, path string
		want         int
		location     string
	}{
		{"GET", "/", http.StatusSeeOther, "/login"},
		{"GET", "/alarms", http.StatusSeeOther, "/login?next=%2Falarms"},
		{"POST", "/settings", http.StatusSeeOther, "/login"},
		{"POST", "/update", http.StatusSeeOther, "/login"},
		{"POST", "/update/install", http.StatusSeeOther, "/login"},
		{"GET", "/status.json", http.StatusUnauthorized, ""},
		{"GET", "/login", http.StatusOK, ""},
		{"HEAD", "/login", http.StatusOK, ""},
		{"POST", "/login/alive", http.StatusNoContent, ""},
		{"GET", "/wifi/networks", http.StatusSeeOther, "/login?next=%2Fwifi%2Fnetworks"},
	} {
		rw := serve(h, c.method, c.path, nil, nil)
		if rw.Code != c.want || rw.Header().Get("Location") != c.location {
			t.Errorf("%s %s without a session: %d %s, want %d %s", c.method, c.path, rw.Code, rw.Header().Get("Location"), c.want, c.location)
		}
	}
	if _, ok := ui.login.showing(time.Now(), false, false); ok {
		t.Error("a request without Sec-Fetch-Dest: document lit the clock")
	}
	cookie := loginCookie(t, ui)
	for _, path := range []string{"/", "/alarms", "/settings", "/update", "/status.json"} {
		if rw := serve(h, "GET", path, nil, cookie); rw.Code != http.StatusOK {
			t.Errorf("GET %s with a session: %d", path, rw.Code)
		}
	}
	if rw := serve(h, "GET", "/", nil, &http.Cookie{Name: sessionCookie, Value: "0123456789abcdef0123456789abcdef"}); rw.Code != http.StatusSeeOther {
		t.Errorf("an unknown session: %d", rw.Code)
	}
	if rw := serve(h, "GET", "/login?next=/alarms", nil, cookie); rw.Code != http.StatusSeeOther || rw.Header().Get("Location") != "/alarms" {
		t.Errorf("the login page with a session: %d %s", rw.Code, rw.Header().Get("Location"))
	}

	rw := serve(h, "POST", "/logout", nil, cookie)
	set := rw.Header().Get("Set-Cookie")
	if rw.Code != http.StatusSeeOther || rw.Header().Get("Location") != "/login?out" || !strings.Contains(set, "session=;") || !strings.Contains(set, "Max-Age=0") {
		t.Errorf("logout: %d %s %s", rw.Code, rw.Header().Get("Location"), set)
	}
	if rw := serve(h, "GET", "/alarms", nil, cookie); rw.Code != http.StatusSeeOther {
		t.Errorf("the session works after logout: %d", rw.Code)
	}
}

func TestLoginPage(t *testing.T) {
	ui := testUI(t, true)
	h := ui.handler()
	rw := serve(h, "GET", "/login", nil, nil)
	if body := rw.Body.String(); !strings.Contains(body, ">Show code<") || strings.Contains(body, `name="code"`) || strings.Contains(body, "<nav>") {
		t.Errorf("a GET without Sec-Fetch-Dest: document:\n%s", body)
	}
	if _, ok := ui.login.showing(time.Now(), false, false); ok {
		t.Error("a request that is not a navigation lit the clock")
	}
	if rw := serve(h, "GET", "/login", nil, nil, "Accept", "text/html,*/*"); !strings.Contains(rw.Body.String(), `name="code"`) {
		t.Errorf("a browser without Sec-Fetch-Dest got no code:\n%s", rw.Body.String())
	}
	ui.login.dismiss()
	if rw := serve(h, "GET", "/login?out", nil, nil, "Sec-Fetch-Dest", "document"); !strings.Contains(rw.Body.String(), ">Show code<") || !strings.Contains(rw.Body.String(), "Logged out.") {
		t.Errorf("the page after a logout:\n%s", rw.Body.String())
	}
	if _, ok := ui.login.showing(time.Now(), false, false); ok {
		t.Error("the page after a logout lit the clock")
	}
	for _, next := range []string{"//evil.example/", "/%5Cevil.example/"} {
		if rw := serve(h, "GET", "/login?next="+next, nil, nil, "Sec-Fetch-Dest", "document"); !strings.Contains(rw.Body.String(), `name="next" value="/"`) {
			t.Errorf("next=%s was kept:\n%s", next, rw.Body.String())
		}
	}
	rw = serve(h, "GET", "/login?next=/alarms", nil, nil, "Sec-Fetch-Dest", "document")
	if body := rw.Body.String(); !strings.Contains(body, `name="code" inputmode="numeric" pattern="[0-9]{4}" maxlength="4" autocomplete="one-time-code" autofocus`) || !strings.Contains(body, `name="next" value="/alarms"`) {
		t.Errorf("a navigation:\n%s", body)
	}
	code, ok := ui.login.showing(time.Now(), false, false)
	if !ok {
		t.Fatal("no code on the display after a navigation")
	}
	wrong := "0000"
	if wrong == code {
		wrong = "0001"
	}
	rw = serve(h, "POST", "/login", url.Values{"code": {wrong}, "next": {"/alarms"}}, nil)
	if rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), "Wrong code, 2 guesses left.") || !strings.Contains(rw.Body.String(), `name="code"`) {
		t.Errorf("a wrong guess: %d\n%s", rw.Code, rw.Body)
	}
	rw = serve(h, "POST", "/login", url.Values{"code": {code}, "next": {"/alarms"}}, nil)
	set := rw.Header().Get("Set-Cookie")
	for _, want := range []string{"session=", "; Path=/", "; Max-Age=604800", "; HttpOnly", "; SameSite=Strict"} {
		if !strings.Contains(set, want) {
			t.Errorf("cookie %q lacks %q", set, want)
		}
	}
	if strings.Contains(set, "Secure") || rw.Code != http.StatusSeeOther || rw.Header().Get("Location") != "/alarms" {
		t.Errorf("login: %d %s %s", rw.Code, rw.Header().Get("Location"), set)
	}
	id := strings.TrimPrefix(strings.Split(set, ";")[0], "session=")
	if rw := serve(h, "GET", "/", nil, &http.Cookie{Name: sessionCookie, Value: id}); rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), `<dd id="codes">none since the last login</dd>`) || !strings.Contains(rw.Body.String(), `action="/logout"`) {
		t.Errorf("the status page after the login: %d\n%s", rw.Code, rw.Body)
	}

	ui.login.show(time.Now(), false, false)
	code, _ = ui.login.showing(time.Now(), false, false)
	rw = serve(h, "POST", "/login", url.Values{"code": {code}, "next": {"http://evil.example/"}}, nil)
	if rw.Header().Get("Location") != "/" {
		t.Errorf("an outside next went to %s", rw.Header().Get("Location"))
	}

	st := *ui.status.Load()
	st.Busy = true
	ui.status.Store(&st)
	rw = serve(h, "GET", "/login", nil, nil, "Sec-Fetch-Dest", "document")
	if !strings.Contains(rw.Body.String(), busyText) || !strings.Contains(rw.Body.String(), ">Try again<") {
		t.Errorf("busy:\n%s", rw.Body)
	}
}

func TestHotspotAddress(t *testing.T) {
	ui := testUI(t, true)
	h := ui.handler()
	cookie := loginCookie(t, ui)
	at := func(ip net.IP, host, method, path string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.Host = host
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: ip, Port: 80}))
		if cookie != nil {
			r.AddCookie(cookie)
		}
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, r)
		return rw
	}
	lan := net.IPv4(192, 168, 1, 20)
	hotspot, portal := "192.168.255.249", "http://192.168.255.249/wifi"
	for _, c := range []struct {
		ip                 net.IP
		host, method, path string
		cookie             *http.Cookie
		want               int
		location           string
	}{
		{wifi.HotspotAddr, hotspot, "GET", "/", nil, http.StatusSeeOther, "/wifi"},
		{wifi.HotspotAddr, hotspot + ":80", "GET", "/", nil, http.StatusSeeOther, "/wifi"},
		{wifi.HotspotAddr, hotspot, "GET", "/alarms", cookie, http.StatusSeeOther, "/wifi"},
		{wifi.HotspotAddr, hotspot, "GET", "/update", cookie, http.StatusSeeOther, "/wifi"},
		{wifi.HotspotAddr, hotspot, "POST", "/update", cookie, http.StatusSeeOther, "/wifi"},
		{wifi.HotspotAddr, hotspot, "GET", "/status.json", cookie, http.StatusSeeOther, "/wifi"},
		{wifi.HotspotAddr, hotspot, "GET", "/wifi", nil, http.StatusSeeOther, "/login?next=%2Fwifi"},
		{wifi.HotspotAddr, hotspot, "GET", "/wifi/networks", cookie, http.StatusOK, ""},
		{wifi.HotspotAddr, hotspot, "GET", "/login", nil, http.StatusOK, ""},
		{wifi.HotspotAddr, "connectivitycheck.gstatic.com", "GET", "/generate_204", nil, http.StatusSeeOther, portal},
		{wifi.HotspotAddr, "captive.apple.com", "GET", "/hotspot-detect.html", cookie, http.StatusSeeOther, portal},
		{wifi.HotspotAddr, "www.msftconnecttest.com:80", "GET", "/connecttest.txt", nil, http.StatusSeeOther, portal},
		{wifi.HotspotAddr, "detectportal.firefox.com", "GET", "/login", nil, http.StatusSeeOther, portal},
		{wifi.HotspotAddr, "", "GET", "/", nil, http.StatusSeeOther, portal},
		{lan, "connectivitycheck.gstatic.com", "GET", "/generate_204", cookie, http.StatusNotFound, ""},
		{lan, lan.String(), "GET", "/alarms", cookie, http.StatusOK, ""},
		{wifi.HotspotAddr, hotspot, "POST", "/logout", cookie, http.StatusSeeOther, "/login?out"},
		{wifi.HotspotAddr, hotspot, "POST", "/login/alive", nil, http.StatusNoContent, ""},
		{lan, lan.String(), "GET", "/alarms", cookie, http.StatusSeeOther, "/login?next=%2Falarms"},
	} {
		rw := at(c.ip, c.host, c.method, c.path, c.cookie)
		if rw.Code != c.want || rw.Header().Get("Location") != c.location {
			t.Errorf("%s %s at %s with host %q: %d %s, want %d %s", c.method, c.path, c.ip, c.host, rw.Code, rw.Header().Get("Location"), c.want, c.location)
		}
	}
	cookie = loginCookie(t, ui)
	r := httptest.NewRequest("GET", "/alarms", nil)
	r.Host = lan.String()
	r.RemoteAddr = "192.168.255.250:1234"
	r.AddCookie(cookie)
	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, r)
	if rw.Code != http.StatusSeeOther || rw.Header().Get("Location") != portal {
		t.Errorf("a hotspot client at the Wi-Fi address: %d %s", rw.Code, rw.Header().Get("Location"))
	}
}

func TestDeviceName(t *testing.T) {
	ui := testUI(t, true)
	h := ui.handler()
	cookie := loginCookie(t, ui)
	rw := serve(h, "POST", "/settings", settingsForm(map[string]string{"device_name": " Bedroom-2"}), cookie)
	if name := ui.status.Load().Settings.DeviceName; rw.Code != http.StatusOK || name != "bedroom-2" || !strings.Contains(rw.Body.String(), "This clock is at http://bedroom-2.local/") {
		t.Errorf("%d %q\n%s", rw.Code, name, rw.Body)
	}
	rw = serve(h, "POST", "/settings", settingsForm(map[string]string{"device_name": "bed room"}), cookie)
	if name := ui.status.Load().Settings.DeviceName; rw.Code != http.StatusBadRequest || name != "bedroom-2" || !strings.Contains(rw.Body.String(), `value="bed room"`) {
		t.Errorf("%d %q\n%s", rw.Code, name, rw.Body)
	}

	for _, host := range []string{"bedroom-2.local", "bedroom-2.local:80"} {
		r := httptest.NewRequest("POST", "/settings", strings.NewReader(settingsForm(map[string]string{"volume": "4"}).Encode()))
		r.Host = host
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", "http://"+host)
		r.AddCookie(cookie)
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, r)
		if rw.Code != http.StatusOK {
			t.Errorf("a form posted at %s: %d", host, rw.Code)
		}
	}
	r := httptest.NewRequest("GET", "/alarms", nil)
	r.Host = "bedroom-2.local"
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: wifi.HotspotAddr, Port: 80}))
	rw = httptest.NewRecorder()
	h.ServeHTTP(rw, r)
	if rw.Code != http.StatusSeeOther || rw.Header().Get("Location") != "http://192.168.255.249/wifi" {
		t.Errorf("the name on the hotspot: %d %s", rw.Code, rw.Header().Get("Location"))
	}
}

func TestNetworksJSON(t *testing.T) {
	ui := testUI(t, true)
	rw := serve(ui.handler(), "GET", "/wifi/networks", nil, loginCookie(t, ui))
	if body := rw.Body.String(); rw.Code != http.StatusOK || !strings.Contains(body, `{"ssid":"Home net","signal":-55,"word":"good"}`) {
		t.Errorf("%d %s", rw.Code, body)
	}
	if rw := serve(ui.handler(), "GET", "/wifi", nil, loginCookie(t, ui)); !strings.Contains(rw.Body.String(), `id="networks"`) || strings.Contains(rw.Body.String(), "Home net") {
		t.Error("the page scanned on load, or has no list")
	}
}
