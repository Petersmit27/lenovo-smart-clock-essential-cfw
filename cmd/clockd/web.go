package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"smart-clock-cfw/internal/buttons"
	"smart-clock-cfw/internal/display"
	"smart-clock-cfw/internal/settings"
	"smart-clock-cfw/internal/weather"
)

const maxAlarmSlots = 10

//go:embed web
var webFiles embed.FS

var pages = map[string]*template.Template{}

func init() {
	for _, page := range []string{"status", "settings", "alarms"} {
		pages[page] = template.Must(template.ParseFS(webFiles, "web/layout.html", "web/"+page+".html"))
	}
}

// status is what the main loop publishes for the web UI, twice per second.
type status struct {
	Valid      bool
	LastSync   time.Time
	Lux        float64
	Step       int
	Brightness display.Brightness
	Muted      bool
	NightLight int
	Ring       *ringing
	Settings   settings.Settings
	Weather    weather.Current
	Alerts     weather.Alerts
}

// request is a change the main loop applies: either change or setTime. The
// loop answers with the problems, none when it was applied.
type request struct {
	change  func(settings.Settings) (settings.Settings, []string)
	setTime time.Time
	done    chan []string
}

type webUI struct {
	status   atomic.Pointer[status]
	requests chan request
	keypad   *os.File
	sensor   string
	accel    string
}

func (w *webUI) serve() {
	server := &http.Server{Addr: ":80", Handler: w.handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute}
	log.Printf("web UI: %v", server.ListenAndServe())
}

// handler refuses POSTs that a browser sends from another web site.
func (w *webUI) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", w.statusPage)
	mux.HandleFunc("GET /status.json", w.statusJSON)
	mux.HandleFunc("POST /set-time", w.setTime)
	mux.HandleFunc("GET /settings", w.settingsPage)
	mux.HandleFunc("POST /settings", w.settingsPage)
	mux.HandleFunc("GET /alarms", w.alarmsPage)
	mux.HandleFunc("POST /alarms", w.alarmsPage)
	return http.MaxBytesHandler(http.NewCrossOriginProtection().Handler(mux), 64<<10)
}

func (w *webUI) apply(r request) []string {
	r.done = make(chan []string, 1)
	w.requests <- r
	return <-r.done
}

func render(rw http.ResponseWriter, page string, data any) {
	if err := pages[page].Execute(rw, data); err != nil {
		log.Printf("web UI: %s: %v", page, err)
	}
}

type row struct{ ID, Label, Value string }

func (w *webUI) rows() []row {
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
	return []row{
		{"time", "Time", clock},
		{"sync", "Last sync", lastSync},
		{"zone", "Time zone", zone + now.Format(" (MST, UTC-07:00)")},
		{"wifi", "Wi-Fi signal", wifiSignal()},
		{"ha", "Home Assistant", "not set up"},
		{"light", "Light", fmt.Sprintf("%.1f lux, display step %d (%s)", st.Lux, st.Step, st.Brightness)},
		{"proximity", "Proximity", readSysfs(w.sensor, "in_proximity_raw")},
		{"accel", "Accelerometer", strings.NewReplacer("= ", " ", "=", " ", ";", ", ").Replace(readSysfs(w.accel, "axis_data"))},
		{"buttons", "Buttons down", w.buttonsDown()},
		{"mute", "Mute switch", onOff(st.Muted)},
		{"nightlight", "Night light", light},
		{"alarm", "Alarm", ring},
		{"location", "Location", locationText(st.Settings)},
		{"weather", "Weather", weatherText(st, time.Now())},
		{"alerts", "Weather alerts", alertsText(st, time.Now())},
	}
}

func (w *webUI) statusPage(rw http.ResponseWriter, r *http.Request) {
	w.renderStatus(rw, nil)
}

func (w *webUI) renderStatus(rw http.ResponseWriter, problems []string) {
	render(rw, "status", map[string]any{"Rows": w.rows(), "Invalid": !w.status.Load().Valid, "Errors": problems})
}

func (w *webUI) statusJSON(rw http.ResponseWriter, r *http.Request) {
	values := map[string]string{}
	for _, row := range w.rows() {
		values[row.ID] = row.Value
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

type field struct {
	Key, Label, Type, Hint string
	Options                []string
}

var settingFields = []field{
	{"time_format", "Time format", "select", "", []string{"24h", "12h"}},
	{"time_zone", "Time zone", "text", "IANA name such as Europe/Amsterdam; empty uses the location's zone, or the system zone", nil},
	{"time_server", "Time server", "text", "host name or address; empty uses the one from DHCP, or pool.ntp.org", nil},
	{"location", "Location", "text", "", nil},
	{"temperature_unit", "Temperature unit", "select", "", []string{"C", "F"}},
	{"weather_alerts", "Weather alerts", "select", "warning icon from MeteoAlarm; auto shows it for places in the Netherlands", []string{"auto", "on", "off"}},
	{"brightness_offset", "Brightness offset", "number", "-9 to 9 steps", nil},
	{"display_off_below_lux", "Display off below", "decimal", "lux; 0 keeps the display on", nil},
	{"volume", "Volume", "number", "1 to 10", nil},
	{"snooze_minutes", "Snooze", "number", "minutes, 1 to 60", nil},
	{"ring_timeout_minutes", "Stop ringing after", "number", "minutes, 1 to 120", nil},
	{"night_light_level", "Night light level", "number", "1 to 255, for the play button", nil},
	{"wake_light", "Wake-up light", "checkbox", "fade the night light in before each alarm", nil},
	{"wake_light_minutes", "Wake-up light fade", "number", "minutes, 1 to 120", nil},
}

func (w *webUI) settingsPage(rw http.ResponseWriter, r *http.Request) {
	values := settings.Values(w.status.Load().Settings)
	var problems []string
	saved := false
	if r.Method == http.MethodPost {
		r.ParseForm()
		changes := map[string]string{}
		for _, f := range settingFields {
			changes[f.Key] = r.PostForm.Get(f.Key)
		}
		problems = w.apply(request{change: func(s settings.Settings) (settings.Settings, []string) { return settings.Apply(s, changes) }})
		if problems != nil {
			maps.Copy(values, changes)
			rw.WriteHeader(http.StatusBadRequest)
		} else {
			values, saved = settings.Values(w.status.Load().Settings), true
		}
	}
	fields := slices.Clone(settingFields)
	for i := range fields {
		if fields[i].Key == "location" {
			fields[i].Hint = "place name, optionally with a country code: Utrecht, NL. " + locationText(w.status.Load().Settings)
		}
	}
	render(rw, "settings", map[string]any{"Fields": fields, "Values": values, "Errors": problems, "Saved": saved})
}

type slotView struct {
	Number  int
	Time    string
	Enabled bool
	Days    []dayView
}

type dayView struct {
	Name    string
	Checked bool
}

var weekOrder = []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday}

func (w *webUI) alarmsPage(rw http.ResponseWriter, r *http.Request) {
	var problems []string
	saved := false
	if r.Method == http.MethodPost {
		var alarms []settings.Alarm
		alarms, problems = alarmsFromForm(r)
		if problems == nil {
			problems = w.apply(request{change: func(s settings.Settings) (settings.Settings, []string) {
				s.Alarms = alarms
				return s, nil
			}})
		}
		if problems != nil {
			rw.WriteHeader(http.StatusBadRequest)
		} else {
			saved = true
		}
	}
	var slots []slotView
	for i, a := range w.status.Load().Settings.Alarms {
		hhmm, _ := a.Time.MarshalText()
		v := slotView{Number: i + 1, Time: string(hhmm), Enabled: a.Enabled}
		for _, d := range weekOrder {
			v.Days = append(v.Days, dayView{d.String()[:3], a.Repeat.Has(d)})
		}
		slots = append(slots, v)
	}
	render(rw, "alarms", map[string]any{"Slots": slots, "Count": len(slots), "Max": maxAlarmSlots, "Errors": problems, "Saved": saved})
}

// alarmsFromForm reads slot n from tn (HH:MM), onn and dn (one value per
// ticked weekday; none means once), and resizes the list to slots.
func alarmsFromForm(r *http.Request) ([]settings.Alarm, []string) {
	r.ParseForm()
	var alarms []settings.Alarm
	var problems []string
	for n := 1; r.PostForm.Has(fmt.Sprint("t", n)); n++ {
		var a settings.Alarm
		if err := a.Time.UnmarshalText([]byte(r.PostForm.Get(fmt.Sprint("t", n)))); err != nil {
			problems = append(problems, fmt.Sprintf("alarm %d: %v", n, err))
		}
		a.Enabled = r.PostForm.Has(fmt.Sprint("on", n))
		for _, day := range r.PostForm[fmt.Sprint("d", n)] {
			i := slices.IndexFunc(weekOrder, func(d time.Weekday) bool { return d.String()[:3] == day })
			if i < 0 {
				problems = append(problems, fmt.Sprintf("alarm %d: %q is not a weekday", n, day))
				continue
			}
			a.Repeat |= 1 << weekOrder[i]
		}
		alarms = append(alarms, a)
	}
	count, err := strconv.Atoi(r.PostForm.Get("slots"))
	if err != nil || count < 1 || count > maxAlarmSlots {
		problems = append(problems, fmt.Sprintf("the number of alarms must be 1 to %d", maxAlarmSlots))
	}
	if problems != nil {
		return nil, problems
	}
	for len(alarms) < count {
		alarms = append(alarms, defaultSlot)
	}
	return alarms[:count], nil
}

var defaultSlot = settings.Defaults().Alarms[0]

// wifiSignal reads the signal level of wlan0 from /proc/net/wireless.
func wifiSignal() string {
	data, _ := os.ReadFile("/proc/net/wireless")
	for line := range strings.Lines(string(data)) {
		if f := strings.Fields(line); len(f) > 3 && f[0] == "wlan0:" {
			return strings.TrimSuffix(f[3], ".") + " dBm"
		}
	}
	return "not connected"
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
	if w.Received.IsZero() {
		return "no data"
	}
	return fmt.Sprintf("%s (%s)", describeWeather(w, st.Settings.TemperatureUnit), age(w.Source, w.Received, now))
}

func alertsText(st *status, now time.Time) string {
	a := st.Alerts
	switch {
	case !st.Settings.AlertsOn():
		return "off"
	case st.Settings.Country != "" && !weather.HasFeed(st.Settings.Country):
		return "no MeteoAlarm feed for " + st.Settings.Country
	case a.Received.IsZero():
		return "no data"
	}
	return fmt.Sprintf("%s (%s)", describeAlerts(a, st.Settings.Zone), age(a.Source, a.Received, now))
}
