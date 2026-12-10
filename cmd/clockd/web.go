package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"smart-clock-cfw/internal/buttons"
	"smart-clock-cfw/internal/display"
	"smart-clock-cfw/internal/esphome"
	"smart-clock-cfw/internal/settings"
	"smart-clock-cfw/internal/weather"
	"smart-clock-cfw/internal/wifi"
)

const maxAlarmSlots = 10

//go:embed web
var webFiles embed.FS

var pages = map[string]*template.Template{}

func init() {
	for _, page := range []string{"status", "settings", "alarms", "wifi", "update", "login", "homeassistant"} {
		pages[page] = template.Must(template.ParseFS(webFiles, "web/layout.html", "web/"+page+".html"))
	}
}

// status is what the main loop publishes for the web UI, twice per second.
type status struct {
	Valid       bool
	LastSync    time.Time
	Lux         float64
	Step        int
	Brightness  display.Brightness
	Muted       bool
	NightLight  int
	Setup       bool
	Busy        bool
	Ring        *ringing
	Settings    settings.Settings
	Weather     weather.Current
	Alerts      weather.Alerts
	WeatherFeed haFeed
	AlertFeed   haFeed
}

// request is a change the main loop applies: change and nightLight,
// startSetup or setTime. The loop answers with the problems, none when it
// was applied. Changes from Home Assistant are saved at most every few
// seconds.
type request struct {
	change        func(settings.Settings) (settings.Settings, []string)
	nightLight    *bool
	media         *esphome.MediaCommand
	homeAssistant bool
	startSetup    bool
	setTime       time.Time
	done          chan []string
}

type webUI struct {
	status   atomic.Pointer[status]
	requests chan request
	login    *login
	ha       *homeAssistant
	scan     func() []wifi.Network
	upload   atomic.Pointer[upload]
	updating sync.Mutex
	keypad   *os.File
	sensor   string
	accel    string
	wifiConf string
}

func (w *webUI) serve() {
	server := &http.Server{Addr: ":80", Handler: w.handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute}
	log.Printf("web UI: %v", server.ListenAndServe())
}

// handler refuses POSTs that a browser sends from another web site, and
// sends a browser without a session to the login page.
func (w *webUI) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", w.statusPage)
	mux.HandleFunc("GET /status.json", w.statusJSON)
	mux.HandleFunc("POST /set-time", w.setTime)
	mux.HandleFunc("GET /settings", w.settingsPage)
	mux.HandleFunc("POST /settings", w.settingsPage)
	mux.HandleFunc("GET /alarms", w.alarmsPage)
	mux.HandleFunc("POST /alarms", w.alarmsPage)
	mux.HandleFunc("GET /wifi", w.wifiPage)
	mux.HandleFunc("GET /wifi/networks", w.networksJSON)
	mux.HandleFunc("POST /wifi", w.wifiPage)
	mux.HandleFunc("GET /homeassistant", w.homeAssistantPage)
	mux.HandleFunc("POST /homeassistant/pair", w.homeAssistantPage)
	mux.HandleFunc("POST /homeassistant/unpair", w.homeAssistantPage)
	mux.HandleFunc("POST /homeassistant/weather", w.homeAssistantPage)
	mux.HandleFunc("POST /homeassistant/wakeword/remove", w.homeAssistantPage)
	mux.HandleFunc("GET /update", w.updatePage)
	mux.HandleFunc("POST /update/install", w.installUpdate)
	mux.HandleFunc("POST /update/cancel", w.cancelUpdate)
	mux.HandleFunc("GET /login", w.loginPage)
	mux.HandleFunc("POST /login", w.loginPage)
	mux.HandleFunc("POST /logout", w.logout)
	mux.HandleFunc("POST /login/alive", func(rw http.ResponseWriter, r *http.Request) {
		w.login.ping(time.Now())
		rw.WriteHeader(http.StatusNoContent)
	})
	outer := http.NewServeMux()
	outer.Handle("/", http.MaxBytesHandler(mux, 64<<10))
	outer.Handle("POST /update", http.MaxBytesHandler(http.HandlerFunc(w.updatePage), maxUpload))
	outer.Handle("POST /homeassistant/wakeword", http.MaxBytesHandler(http.HandlerFunc(w.homeAssistantPage), maxWakeManifest+maxWakeModel+64<<10))
	return http.NewCrossOriginProtection().Handler(w.gate(outer))
}

// gate sends a phone's connectivity probe on the setup hotspot to the Wi-Fi
// page at the hotspot address, which makes the phone open it as the
// network's sign-in page; lets the hotspot reach only the login and Wi-Fi
// pages; and every other page only with a session.
func (w *webUI) gate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if onHotspot(r) && !hotspotHost(r.Host) {
			http.Redirect(rw, r, "http://"+wifi.HotspotAddr.String()+"/wifi", http.StatusSeeOther)
			return
		}
		if onHotspot(r) && path != "/login" && path != "/login/alive" && path != "/logout" && path != "/wifi" && path != "/wifi/networks" {
			http.Redirect(rw, r, "/wifi", http.StatusSeeOther)
			return
		}
		if path == "/login" || path == "/login/alive" || path == "/logout" {
			next.ServeHTTP(rw, r)
			return
		}
		id, ok, refreshed := w.session(r)
		switch {
		case !ok && path == "/status.json":
			http.Error(rw, "login needed", http.StatusUnauthorized)
			return
		case !ok && r.Method == http.MethodGet:
			http.Redirect(rw, r, loginURL(path), http.StatusSeeOther)
			return
		case !ok:
			http.Redirect(rw, r, "/login", http.StatusSeeOther)
			return
		case refreshed:
			setSession(rw, id)
		}
		next.ServeHTTP(rw, r)
	})
}

// onHotspot: the request came to the hotspot address, or from a client on
// its network, which can also reach the Wi-Fi address through the clock.
func onHotspot(r *http.Request) bool {
	local, _ := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return local != nil && local.IP.Equal(wifi.HotspotAddr) || wifi.HotspotNet.Contains(net.ParseIP(host))
}

// hotspotHost: the Host header is the hotspot address, with or without a port.
func hotspotHost(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return host == wifi.HotspotAddr.String()
}

func loginURL(next string) string {
	if next == "/" {
		return "/login"
	}
	return "/login?" + url.Values{"next": {next}}.Encode()
}

// safeNext keeps a path on this site: one that starts with a single slash.
func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || len(next) > 1 && (next[1] == '/' || next[1] == '\\') {
		return "/"
	}
	return next
}

func (w *webUI) session(r *http.Request) (id string, ok, refreshed bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return "", false, false
	}
	ok, refreshed = w.login.valid(c.Value, time.Now())
	return c.Value, ok, refreshed
}

func setSession(rw http.ResponseWriter, id string) {
	http.SetCookie(rw, &http.Cookie{Name: sessionCookie, Value: id, Path: "/", MaxAge: int(sessionLife.Seconds()), HttpOnly: true, SameSite: http.SameSiteStrictMode})
}

// loginPage shows a code on the clock for a browser navigation; another
// client gets a button for it, so that a scanner does not light up the
// clock. A post with a code is a guess.
func (w *webUI) loginPage(rw http.ResponseWriter, r *http.Request) {
	now := time.Now()
	st := w.status.Load()
	next := safeNext(r.FormValue("next"))
	if _, ok, _ := w.session(r); ok {
		http.Redirect(rw, r, next, http.StatusSeeOther)
		return
	}
	data := map[string]any{"Next": next}
	if r.URL.Query().Has("out") {
		data["Note"] = "Logged out."
	}
	if r.Method == http.MethodPost && r.PostForm.Has("code") {
		session, message := w.login.guess(r.PostForm.Get("code"), now, st.Busy, st.Setup, r.RemoteAddr)
		if session != "" {
			setSession(rw, session)
			http.Redirect(rw, r, next, http.StatusSeeOther)
			return
		}
		data["Message"] = message
	}
	if r.Method != http.MethodPost && (!navigation(r) || r.URL.Query().Has("out")) {
		data["Button"] = true
	} else {
		data["Reason"] = w.login.show(now, st.Busy, st.Setup)
	}
	render(rw, "login", data)
}

func (w *webUI) logout(rw http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		w.login.logout(c.Value, r.RemoteAddr)
	}
	http.SetCookie(rw, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	http.Redirect(rw, r, "/login?out", http.StatusSeeOther)
}

// navigation: a page load by a browser, which sends Sec-Fetch-Dest; an
// older browser without it still asks for HTML, which curl and scanners do not.
func navigation(r *http.Request) bool {
	if dest := r.Header.Get("Sec-Fetch-Dest"); dest != "" {
		return dest == "document"
	}
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

func (w *webUI) apply(r request) []string {
	r.done = make(chan []string, 1)
	w.requests <- r
	return <-r.done
}

func render(rw http.ResponseWriter, page string, data map[string]any) {
	data["Page"] = page
	if err := pages[page].Execute(rw, data); err != nil {
		log.Printf("web UI: %s: %v", page, err)
	}
}

type row struct{ ID, Label, Value string }

type statusCard struct {
	Title, Icon string
	Rows        []row
}

func (w *webUI) statusCards() []statusCard {
	st := w.status.Load()
	now := time.Now().In(st.Settings.Zone)
	layout := "Mon 2 Jan 2006 15:04:05"
	if st.Settings.TimeFormat == "12h" {
		layout = "Mon 2 Jan 2006 3:04:05 PM"
	}
	clock := now.Format(layout)
	if !st.Valid {
		clock = "not valid (system time " + clock + ")"
	}
	lastSync := "none since clockd started"
	if !st.LastSync.IsZero() {
		lastSync = st.LastSync.In(st.Settings.Zone).Format("Mon 2 Jan 15:04:05")
	}
	zone := st.Settings.TimeZone
	if zone == "" && st.Settings.Place.TimeZone != "" {
		zone = st.Settings.Place.TimeZone + ", from the location"
	} else if zone == "" {
		zone = "system zone"
	}
	ring := "none"
	if r := st.Ring; r != nil && r.snoozed() {
		ring = fmt.Sprintf("alarm %d snoozed until %s", r.slot+1, r.snoozedUntil.In(st.Settings.Zone).Format("15:04"))
	} else if r != nil {
		ring = fmt.Sprintf("alarm %d ringing", r.slot+1)
	}
	light := "off"
	if st.NightLight > 0 {
		light = strconv.Itoa(st.NightLight)
	}
	return []statusCard{
		{"Clock", "clock", []row{
			{"time", "Time", clock},
			{"sync", "Last sync", lastSync},
			{"zone", "Time zone", zone + now.Format(" (MST, UTC-07:00)")},
		}},
		{"Network", "wifi", []row{
			{"wifi", "Wi-Fi signal", wifiSignal()},
			{"hotspot", "Setup hotspot", onOff(st.Setup)},
			{"codes", "Wrong codes", wrongCodesText(w.login.wrongCount())},
			{"access", "Developer access", developerAccessText(st.Settings.DeveloperAccess)},
		}},
		{"Sensors", "sensors", []row{
			{"light", "Light", fmt.Sprintf("%.1f lux, display step %d (%s)", st.Lux, st.Step, st.Brightness)},
			{"proximity", "Proximity", proximityText(readSysfs(w.sensor, "in_proximity_raw"))},
			{"accel", "Accelerometer", accelText(readSysfs(w.accel, "axis_data"))},
			{"buttons", "Buttons down", w.buttonsDown()},
			{"mute", "Mute switch", onOff(st.Muted)},
		}},
		{"Alarm and light", "bell", []row{
			{"nightlight", "Night light", light},
			{"alarm", "Alarm", ring},
		}},
		{"Weather", "cloud", []row{
			{"location", "Location", locationText(st.Settings)},
			{"weather", "Weather", weatherText(st, time.Now())},
			{"alerts", "Weather alerts", alertsText(st, time.Now())},
		}},
	}
}

func (w *webUI) statusPage(rw http.ResponseWriter, r *http.Request) {
	if w.status.Load().Setup {
		http.Redirect(rw, r, "/wifi", http.StatusSeeOther)
		return
	}
	w.renderStatus(rw, nil)
}

func (w *webUI) renderStatus(rw http.ResponseWriter, problems []string) {
	render(rw, "status", map[string]any{"Cards": w.statusCards(), "Invalid": !w.status.Load().Valid, "Errors": problems})
}

func (w *webUI) statusJSON(rw http.ResponseWriter, r *http.Request) {
	values := map[string]string{}
	for _, c := range w.statusCards() {
		for _, row := range c.Rows {
			values[row.ID] = row.Value
		}
	}
	rw.Header().Set("Content-Type", "application/json")
	json.NewEncoder(rw).Encode(values)
}

func (w *webUI) setTime(rw http.ResponseWriter, r *http.Request) {
	problems := []string{"the browser sent no time; this needs JavaScript"}
	if ms, err := strconv.ParseInt(r.FormValue("unix_ms"), 10, 64); err == nil {
		problems = w.apply(request{setTime: time.UnixMilli(ms)})
	}
	if problems != nil {
		rw.WriteHeader(http.StatusBadRequest)
		w.renderStatus(rw, problems)
		return
	}
	http.Redirect(rw, r, "/", http.StatusSeeOther)
}

// A read-only card or field is shown disabled and left out of the change.
type card struct {
	Title, Icon string
	ReadOnly    bool
	Fields      []field
}

type field struct {
	Key, Label, Type, Hint string
	Options                []string
	ReadOnly               bool
}

var settingCards = []card{
	{Title: "Clock", Icon: "clock", Fields: []field{
		{Key: "time_format", Label: "Time format", Type: "select", Options: settings.TimeFormats},
		{Key: "time_zone", Label: "Time zone", Type: "text", Hint: "IANA name such as Europe/Amsterdam; empty uses the location's zone, or the system zone"},
		{Key: "time_server", Label: "Time server", Type: "text", Hint: "host name or address; empty uses the one from DHCP, or pool.ntp.org"},
	}},
	{Title: "Display", Icon: "display", Fields: []field{
		{Key: "brightness_offset", Label: "Brightness offset", Type: "number", Hint: "-9 to 9 steps"},
		{Key: "display_off_below_lux", Label: "Display off below", Type: "decimal", Hint: "lux, 0 to 50; 0 keeps the display on"},
	}},
	{Title: "Sound", Icon: "bell", Fields: []field{
		{Key: "volume", Label: "Alarm volume", Type: "number", Hint: "1 to 10"},
		{Key: "media_volume", Label: "Media volume", Type: "number", Hint: "1 to 10, for media and announcements from Home Assistant"},
		{Key: "snooze_minutes", Label: "Snooze", Type: "number", Hint: "minutes, 1 to 60"},
		{Key: "ring_timeout_minutes", Label: "Stop ringing after", Type: "number", Hint: "minutes, 1 to 120"},
		{Key: "wake_word_sensitivity", Label: "Wake word sensitivity", Type: "select", Options: settings.Sensitivities},
		{Key: "wake_sound", Label: "Wake sound", Type: "select", Hint: "played when the clock hears the wake word", Options: settings.WakeSounds},
	}},
	{Title: "Night light", Icon: "lamp", Fields: []field{
		{Key: "night_light_level", Label: "Night light level", Type: "number", Hint: "1 to 255, for holding minus"},
		{Key: "wake_light", Label: "Wake-up light", Type: "checkbox", Hint: "fade the night light in before each alarm"},
		{Key: "wake_light_minutes", Label: "Wake-up light fade", Type: "number", Hint: "minutes, 1 to 120"},
	}},
	{Title: "Weather", Icon: "cloud", Fields: []field{
		{Key: "location", Label: "Location", Type: "text", Hint: "place name, optionally with a country code: Utrecht, NL"},
		{Key: "temperature_unit", Label: "Temperature unit", Type: "select", Options: settings.TemperatureUnits},
		{Key: "weather_alerts", Label: "Weather alerts", Type: "select", Hint: "warning icon from MeteoAlarm; auto shows it for places in the Netherlands", Options: settings.WeatherAlerts},
	}},
	{Title: "Network", Icon: "wifi", Fields: []field{
		{Key: "device_name", Label: "Name", Type: "text", Hint: "lowercase letters, digits and hyphens, at most 31 characters"},
	}},
	{Title: "Developer access", Icon: "terminal", Fields: []field{
		{Key: "developer_access", Label: "Developer access", Type: "checkbox", Hint: "opens adb as root on port 5555 and a root shell over SSH on port 22 to everyone on the network, without a password; adb over USB stays on"},
	}},
}

func (w *webUI) settingsPage(rw http.ResponseWriter, r *http.Request) {
	values := settings.Values(w.status.Load().Settings)
	base := ""
	var problems []string
	saved := false
	if r.Method == http.MethodPost {
		r.ParseForm()
		base = r.PostForm.Get("base")
		// Only fields that differ from the page's load-time snapshot are
		// saved, so a change made at the clock (the buttons) survives a save.
		var loaded map[string]string
		json.Unmarshal([]byte(base), &loaded)
		changes := map[string]string{}
		for _, c := range settingCards {
			for _, f := range c.Fields {
				if c.ReadOnly || f.ReadOnly {
					continue
				}
				posted := r.PostForm.Get(f.Key)
				if f.Type == "checkbox" {
					posted = strconv.FormatBool(r.PostForm.Has(f.Key))
				}
				if f.Key == "device_name" {
					posted = strings.ToLower(strings.TrimSpace(posted))
				}
				if old, ok := loaded[f.Key]; !ok || old != posted {
					changes[f.Key] = posted
				}
			}
		}
		problems = w.apply(request{change: func(s settings.Settings) (settings.Settings, []string) { return settings.Apply(s, changes) }})
		if problems != nil {
			maps.Copy(values, changes)
			rw.WriteHeader(http.StatusBadRequest)
		} else {
			values, saved = settings.Values(w.status.Load().Settings), true
			b, _ := json.Marshal(values)
			base = string(b)
		}
	} else {
		b, _ := json.Marshal(values)
		base = string(b)
	}
	st := w.status.Load().Settings
	notes := map[string]string{"location": locationText(st), "device_name": "This clock is at http://" + st.DeviceName + ".local/"}
	render(rw, "settings", map[string]any{"Cards": settingCards, "Values": values, "Notes": notes, "Errors": problems, "Saved": saved, "Base": base})
}

type slotView struct {
	Number  int
	Time    string
	Enabled bool
	Silent  bool
	Days    []dayView
}

type dayView struct {
	Name    string
	Checked bool
}

var weekOrder = []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday}

// alarmBase is one alarm slot in the page's hidden snapshot, in the format
// the form posts: the time as HH:MM, the switch, and the ticked weekdays.
type alarmBase struct {
	Time    string   `json:"time"`
	Enabled bool     `json:"enabled"`
	Silent  bool     `json:"silent"`
	Days    []string `json:"days"`
}

func alarmBaseOf(alarms []settings.Alarm) []alarmBase {
	var base []alarmBase
	for _, a := range alarms {
		hhmm, _ := a.Time.MarshalText()
		b := alarmBase{Time: string(hhmm), Enabled: a.Enabled, Silent: a.Silent}
		for _, d := range weekOrder {
			if a.Repeat.Has(d) {
				b.Days = append(b.Days, d.String()[:3])
			}
		}
		base = append(base, b)
	}
	return base
}

// sameAlarm reports whether the posted slot n is what the page was loaded
// with, so a change made at the clock (set mode) can keep the live slot.
func sameAlarm(a settings.Alarm, b alarmBase) bool {
	hhmm, _ := a.Time.MarshalText()
	if string(hhmm) != b.Time || a.Enabled != b.Enabled || a.Silent != b.Silent {
		return false
	}
	var days settings.Days
	for _, day := range b.Days {
		i := slices.IndexFunc(weekOrder, func(d time.Weekday) bool { return d.String()[:3] == day })
		if i < 0 {
			return false
		}
		days |= 1 << weekOrder[i]
	}
	return a.Repeat == days
}

func (w *webUI) alarmsPage(rw http.ResponseWriter, r *http.Request) {
	var problems []string
	saved := false
	var slots []slotView
	count := ""
	base := ""
	if r.Method == http.MethodPost {
		var alarms []settings.Alarm
		var entered []slotView
		alarms, entered, problems = alarmsFromForm(r)
		base = r.PostForm.Get("base")
		count = r.PostForm.Get("slots")
		if problems == nil {
			var loaded []alarmBase
			json.Unmarshal([]byte(base), &loaded)
			live := w.status.Load().Settings.Alarms
			for n, a := range alarms {
				if n < len(loaded) && n < len(live) && sameAlarm(a, loaded[n]) {
					alarms[n] = live[n]
				}
			}
			problems = w.apply(request{change: func(s settings.Settings) (settings.Settings, []string) {
				s.Alarms = alarms
				return s, nil
			}})
		}
		if problems != nil {
			rw.WriteHeader(http.StatusBadRequest)
			slots = entered
		} else {
			saved = true
		}
	}
	if slots == nil {
		live := w.status.Load().Settings.Alarms
		for i, a := range live {
			hhmm, _ := a.Time.MarshalText()
			v := slotView{Number: i + 1, Time: string(hhmm), Enabled: a.Enabled, Silent: a.Silent}
			for _, d := range weekOrder {
				v.Days = append(v.Days, dayView{d.String()[:3], a.Repeat.Has(d)})
			}
			slots = append(slots, v)
		}
		count = strconv.Itoa(len(slots))
		b, _ := json.Marshal(alarmBaseOf(live))
		base = string(b)
	}
	render(rw, "alarms", map[string]any{"Slots": slots, "Count": count, "Max": maxAlarmSlots, "Errors": problems, "Saved": saved, "Base": base})
}

// alarmsFromForm reads slot n from tn (HH:MM), onn, sn (silent) and dn (one
// value per ticked weekday; none means once), and resizes the list to slots.
// It also returns the slots as entered, so a rejected form can show them again.
func alarmsFromForm(r *http.Request) ([]settings.Alarm, []slotView, []string) {
	r.ParseForm()
	var alarms []settings.Alarm
	var entered []slotView
	var problems []string
	for n := 1; r.PostForm.Has(fmt.Sprint("t", n)); n++ {
		var a settings.Alarm
		raw := r.PostForm.Get(fmt.Sprint("t", n))
		if err := a.Time.UnmarshalText([]byte(raw)); err != nil {
			problems = append(problems, fmt.Sprintf("alarm %d: %v", n, err))
		}
		a.Enabled = r.PostForm.Has(fmt.Sprint("on", n))
		a.Silent = r.PostForm.Has(fmt.Sprint("s", n))
		for _, day := range r.PostForm[fmt.Sprint("d", n)] {
			i := slices.IndexFunc(weekOrder, func(d time.Weekday) bool { return d.String()[:3] == day })
			if i < 0 {
				problems = append(problems, fmt.Sprintf("alarm %d: %q is not a weekday", n, day))
				continue
			}
			a.Repeat |= 1 << weekOrder[i]
		}
		v := slotView{Number: n, Time: raw, Enabled: a.Enabled, Silent: a.Silent}
		for _, d := range weekOrder {
			v.Days = append(v.Days, dayView{d.String()[:3], a.Repeat.Has(d)})
		}
		alarms = append(alarms, a)
		entered = append(entered, v)
	}
	count, err := strconv.Atoi(r.PostForm.Get("slots"))
	if err != nil || count < 1 || count > maxAlarmSlots {
		problems = append(problems, fmt.Sprintf("the number of alarms must be 1 to %d", maxAlarmSlots))
	}
	if problems != nil {
		return nil, entered, problems
	}
	for len(alarms) < count {
		alarms = append(alarms, defaultSlot)
	}
	return alarms[:count], entered, nil
}

var defaultSlot = settings.Defaults().Alarms[0]

func wifiSignal() string {
	dBm, ok := wifi.Signal()
	if !ok {
		return "not connected"
	}
	return fmt.Sprintf("%d dBm (%s)", dBm, signalWord(dBm))
}

func wrongCodesText(n int) string {
	if n == 0 {
		return "none since the last login"
	}
	return fmt.Sprintf("%d since the last login", n)
}

func developerAccessText(on bool) string {
	if on {
		return "on: adb and SSH open on the network"
	}
	return "off: adb over USB only"
}

func signalWord(dBm int) string {
	switch {
	case dBm >= -50:
		return "excellent"
	case dBm >= -60:
		return "good"
	case dBm >= -70:
		return "fair"
	}
	return "bad"
}

func proximityText(raw string) string {
	n, err := strconv.Atoi(raw)
	switch {
	case err != nil:
		return raw
	case n >= 20:
		return raw + " (something near)"
	}
	return raw + " (nothing near)"
}

func accelText(data string) string {
	var x, y, z int
	if _, err := fmt.Sscanf(strings.ReplaceAll(data, " ", ""), "x=%d;y=%d;z=%d", &x, &y, &z); err != nil {
		return data
	}
	return fmt.Sprintf("x %d, y %d, z %d (%s)", x, y, z, orientation(x, y, z))
}

// orientation needs one axis at 0.7 g (360 counts; 1 g is about 512), so
// within about 45 degrees of a position. The axes point up, right and back.
func orientation(x, y, z int) string {
	for _, a := range []struct {
		value    int
		pos, neg string
	}{{x, "upright", "upside down"}, {y, "on its left side", "on its right side"}, {z, "on its face", "on its back"}} {
		switch {
		case a.value >= 360:
			return a.pos
		case a.value <= -360:
			return a.neg
		}
	}
	return "tilted"
}

func (w *webUI) buttonsDown() string {
	if w.keypad == nil {
		return "unknown"
	}
	var down []string
	for _, k := range []buttons.Key{buttons.Alarm, buttons.Minus, buttons.Plus, buttons.Play} {
		if d, _ := buttons.IsDown(w.keypad, k); d {
			down = append(down, k.String())
		}
	}
	if down == nil {
		return "none"
	}
	return strings.Join(down, ", ")
}

func readSysfs(dir, name string) string {
	if dir == "" {
		return "unknown"
	}
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(data))
}

func locationText(s settings.Settings) string {
	switch {
	case s.Location == "":
		return "Not set: no weather."
	case s.Place.Name == "":
		return "Being looked up, or not found."
	}
	found := fmt.Sprintf("%s (%.4f, %.4f), time zone %s.", s.Place.Name, s.Latitude, s.Longitude, s.Place.TimeZone)
	if s.Place.Query != s.Location {
		return fmt.Sprintf("%q is being looked up, or was not found. Still in use: %s", s.Location, found)
	}
	return "Found: " + found
}

func weatherText(st *status, now time.Time) string {
	w := st.Weather
	switch {
	case st.WeatherFeed.active(now) && w.Received.IsZero():
		return "waiting for Home Assistant"
	case w.Received.IsZero():
		return "no data"
	case w.Source == fromHomeAssistant:
		return fmt.Sprintf("%s (%s: %s)", describeWeather(w, st.Settings.TemperatureUnit), st.WeatherFeed.entity, feedNote(st.WeatherFeed, "", st.Settings, now))
	}
	return fmt.Sprintf("%s (%s)", describeWeather(w, st.Settings.TemperatureUnit), age(w.Source, w.Received, now))
}

func alertsText(st *status, now time.Time) string {
	a := st.Alerts
	switch {
	case st.AlertFeed.active(now) && a.Received.IsZero():
		return "waiting for Home Assistant"
	case a.Source == fromHomeAssistant:
		return fmt.Sprintf("%s (%s: %s)", warningText(a, true, now), st.AlertFeed.entity, feedNote(st.AlertFeed, "", st.Settings, now))
	case !st.Settings.AlertsOn():
		return "off"
	case st.Settings.Country != "" && !weather.HasFeed(st.Settings.Country):
		return "no MeteoAlarm feed for " + st.Settings.Country
	case a.Received.IsZero():
		return "no data"
	}
	return fmt.Sprintf("%s (%s)", describeAlerts(a, st.Settings.Zone), age(a.Source, a.Received, now))
}
