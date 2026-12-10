package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"smart-clock-cfw/internal/buttons"
	"smart-clock-cfw/internal/esphome"
	"smart-clock-cfw/internal/mdns"
	"smart-clock-cfw/internal/settings"
	"smart-clock-cfw/internal/weather"
)

const (
	homeAssistantPath = "/data/cfw/homeassistant.json"
	homeAssistantAddr = ":6053"
	pairWindow        = 5 * time.Minute
	lightEvery        = 10 * time.Second
	pairText          = "PAIr"
	signalEvery       = time.Minute
	signalChange      = 3
	syncedFor         = 3 * time.Hour
	maxStateText      = 255
)

var commandEvery = 50 * time.Millisecond

var repeatOptions = []string{"once", "weekdays", "weekend", "daily", "custom"}

var (
	illuminance  = &esphome.Sensor{ID: "illuminance", Name: "Illuminance", Unit: "lx", DeviceClass: "illuminance", Decimals: 1, StateClass: esphome.StateClassMeasurement}
	muteSwitch   = &esphome.BinarySensor{ID: "mute", Name: "Mute switch"}
	pressTypes   = []string{"press", "hold"}
	buttonEvents = map[buttons.Key]*esphome.Event{
		buttons.Alarm: {ID: "alarm_button", Name: "Alarm button", DeviceClass: "button", Types: pressTypes},
		buttons.Play:  {ID: "play_button", Name: "Play button", DeviceClass: "button", Types: pressTypes},
		buttons.Plus:  {ID: "plus_button", Name: "Plus button", DeviceClass: "button", Types: pressTypes},
		buttons.Minus: {ID: "minus_button", Name: "Minus button", DeviceClass: "button", Types: pressTypes},
	}
	tapEvent     = &esphome.Event{ID: "tap", Name: "Tap", Types: []string{"tap"}}
	alarmEvent   = &esphome.Event{ID: "alarm", Name: "Alarm", Types: []string{"ringing", "snoozed", "dismissed", "timeout"}}
	alarmRinging = &esphome.BinarySensor{ID: "alarm_ringing", Name: "Alarm ringing"}
	ringingAlarm = &esphome.Sensor{ID: "ringing_alarm", Name: "Ringing alarm"}
	timeSynced   = &esphome.BinarySensor{ID: "time_synced", Name: "Time synced", Diagnostic: true}
	signalSensor = &esphome.Sensor{ID: "wifi_signal", Name: "Wi-Fi signal", Unit: "dBm", DeviceClass: "signal_strength", StateClass: esphome.StateClassMeasurement, Diagnostic: true}
	entities     = []esphome.Entity{illuminance, muteSwitch, buttonEvents[buttons.Alarm], buttonEvents[buttons.Play],
		buttonEvents[buttons.Plus], buttonEvents[buttons.Minus], tapEvent, alarmEvent, alarmRinging, ringingAlarm, timeSynced, signalSensor}
	// Home Assistant converts all media to the first format of its purpose
	// with ffmpeg; 48 kHz is the speaker's rate.
	mediaFormats = []esphome.MediaFormat{
		{Format: "flac", SampleRate: 48000, Channels: 2, SampleBytes: 2},
		{Format: "flac", SampleRate: 48000, Channels: 2, SampleBytes: 2, Announcement: true},
	}
)

// homeAssistant is the pairing with Home Assistant over the ESPHome API:
// the key, the pairing window and the server. The main loop and the web
// handlers share it under its mutex; the server calls provisioned.
type homeAssistant struct {
	mu         sync.Mutex
	path       string
	addr       string
	server     *esphome.Server
	device     esphome.Device
	key        []byte
	until      time.Time
	light      float32
	lightSent  time.Time
	signal     int
	signalRead time.Time

	// apply passes a change to the main loop, as the web UI does.
	apply      func(request) []string
	cmdMu      sync.Mutex
	lastCmd    time.Time
	nightLight *esphome.Light
	media      *esphome.MediaPlayer
	numbers    []*esphome.Number
	selects    []*esphome.Select
	warning    *esphome.TextSensor
	slots      []alarmSlot
	pushed     controlStates
	subs       []esphome.Subscription
}

type controlStates struct {
	s       settings.Settings
	lightOn bool
	warning string
}

// alarmSlot is the entities of one alarm slot. Their names are numbered,
// so a slot keeps its entities in Home Assistant.
type alarmSlot struct {
	time   *esphome.Time
	on     *esphome.Switch
	repeat *esphome.Select
	silent *esphome.Switch
}

type homeAssistantFile struct {
	Key string `json:"noise_psk"`
}

func loadHomeAssistant(path, addr string, device esphome.Device, slots int, apply func(request) []string, voice chan<- esphome.VoiceMessage) *homeAssistant {
	h := &homeAssistant{path: path, addr: addr, device: device, apply: apply}
	h.nightLight = &esphome.Light{ID: "night_light", Name: "Night light", Set: h.setNightLight}
	h.media = &esphome.MediaPlayer{ID: "media_player", Name: "Media player", Formats: mediaFormats, Set: h.mediaCommand}
	h.numbers = []*esphome.Number{
		h.settingNumber("brightness_offset", "Brightness offset", "", settings.MinBrightnessOffset, settings.MaxBrightnessOffset, 1),
		h.settingNumber("display_off_below_lux", "Display off below", "lx", 0, settings.MaxDisplayOffBelowLux, 0.1),
		h.settingNumber("volume", "Volume", "", settings.MinVolume, settings.MaxVolume, 1),
	}
	h.selects = []*esphome.Select{
		h.settingSelect("time_format", "Time format", settings.TimeFormats),
		h.settingSelect("temperature_unit", "Temperature unit", settings.TemperatureUnits),
		h.settingSelect("weather_alerts", "Weather alerts", settings.WeatherAlerts),
		h.settingSelect("wake_word_sensitivity", "Wake word sensitivity", settings.Sensitivities),
		h.settingSelect("wake_sound", "Wake sound", settings.WakeSounds),
	}
	h.warning = &esphome.TextSensor{ID: "weather_warning", Name: "Weather warning"}
	h.resize(slots)
	h.server = esphome.New(device, h.entities()...)
	h.server.Debugf = debugf
	h.server.OnKey = h.provisioned
	h.server.Voice = func(m esphome.VoiceMessage) { voice <- m }
	h.server.FetchWakeWord = fetchWakeWord
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return h
	}
	var f homeAssistantFile
	if err == nil {
		err = json.Unmarshal(data, &f)
	}
	var key []byte
	if err == nil {
		key, err = base64.StdEncoding.DecodeString(f.Key)
	}
	if err == nil && len(key) != 32 {
		err = errors.New("the key is not 32 bytes")
	}
	if err != nil {
		log.Printf("home assistant: %s: %v; not paired", path, err)
		return h
	}
	h.key = key
	if err := h.server.Listen(addr, key); err != nil {
		log.Printf("home assistant: paired, but %v", err)
		return h
	}
	log.Printf("home assistant: paired, listening on port 6053")
	return h
}

// pair opens the pairing window: the port takes plaintext and the zero key
// for 5 minutes, and the first client that sets a key pairs.
func (h *homeAssistant) pair(now time.Time) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.key != nil {
		return errors.New("the clock is already paired; unpair it first")
	}
	if err := h.server.Listen(h.addr, nil); err != nil {
		return err
	}
	h.until = now.Add(pairWindow)
	log.Printf("home assistant: pairing window open for %s", pairWindow)
	return nil
}

// provisioned saves the key that Home Assistant set; it is refused outside
// the pairing window.
func (h *homeAssistant) provisioned(key []byte) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.key != nil || h.until.IsZero() {
		return errors.New("no pairing window is open")
	}
	data, _ := json.MarshalIndent(homeAssistantFile{base64.StdEncoding.EncodeToString(key)}, "", "  ")
	if err := settings.WriteFileMode(h.path, append(data, '\n'), 0o600); err != nil {
		return err
	}
	h.key, h.until = key, time.Time{}
	log.Printf("home assistant: paired, key saved in %s", h.path)
	return nil
}

// unpair wipes the key and closes the port.
func (h *homeAssistant) unpair(why string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := os.Remove(h.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("home assistant: %v", err)
	}
	if h.key == nil && h.until.IsZero() {
		return
	}
	h.key, h.until = nil, time.Time{}
	h.server.Close()
	log.Printf("home assistant: %s: key removed, port 6053 closed", why)
}

// tick closes a pairing window that ran out, and reports whether one is open.
func (h *homeAssistant) tick(now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.until.IsZero() && !now.Before(h.until) {
		h.until = time.Time{}
		h.server.Close()
		log.Printf("home assistant: pairing window closed without pairing, port 6053 closed")
	}
	return !h.until.IsZero()
}

func (h *homeAssistant) setDevice(d esphome.Device) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if d != h.device {
		h.device = d
		h.server.SetDevice(d)
	}
}

// services is the _esphomelib._tcp record while pairing or paired, with
// the TXT records of ESPHome's mdns component that Home Assistant reads.
func (h *homeAssistant) services() []mdns.Service {
	h.mu.Lock()
	defer h.mu.Unlock()
	text := []string{"version=" + h.device.Version, "mac=" + strings.ToLower(strings.ReplaceAll(h.device.MAC, ":", "")), "network=wifi"}
	switch {
	case h.key != nil:
		text = append(text, "api_encryption=Noise_NNpsk0_25519_ChaChaPoly_SHA256")
	case !h.until.IsZero():
		text = append(text, "api_encryption_supported=Noise_NNpsk0_25519_ChaChaPoly_SHA256", "api_provisioning=zero-psk")
	default:
		return nil
	}
	return []mdns.Service{{Type: "_esphomelib._tcp", Port: 6053, Text: text}}
}

// setLight sends the light level, rounded to 0.1 lux, at most every 10 s,
// when it changed by 0.2 lux and by a tenth: the sensor's last digit
// flickers, and every value sent is a row in Home Assistant's history.
func (h *homeAssistant) setLight(now time.Time, lux float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	v := float32(math.Round(lux*10) / 10)
	if change := math.Abs(float64(v - h.light)); !h.lightSent.IsZero() && (change < 0.15 || change < float64(h.light)/10 || now.Sub(h.lightSent) < lightEvery) {
		return
	}
	h.light, h.lightSent = v, now
	h.server.SetSensor(illuminance, v)
}

// press fires the button's event: press for a short press, hold for a long
// one. The reset chord fires nothing.
func (h *homeAssistant) press(p buttons.Press) {
	if e := buttonEvents[p.Key]; e != nil && int(p.Kind) < len(pressTypes) {
		h.server.Fire(e, pressTypes[p.Kind])
	}
}

func (h *homeAssistant) tap() { h.server.Fire(tapEvent, "tap") }

// alarm sets the Ringing alarm sensor before a ringing event, so an
// automation started by the event reads the alarm that caused it.
func (h *homeAssistant) alarm(what string, slot int) {
	if what == "ringing" {
		h.setRingingAlarm(slot)
	}
	h.server.Fire(alarmEvent, what)
}

func (h *homeAssistant) setRingingAlarm(slot int) { h.server.SetSensor(ringingAlarm, float32(slot)) }

// setRinging is the state the alarm events cannot give: an event that Home
// Assistant missed, or a restart of clockd while an alarm rang, leaves the
// last event standing.
func (h *homeAssistant) setRinging(ringing bool) { h.server.SetBinarySensor(alarmRinging, ringing) }

func (h *homeAssistant) setMuted(muted bool) { h.server.SetBinarySensor(muteSwitch, muted) }

// setSynced is on while the last sync with the time server is less than
// 3 hours old: it syncs every hour.
func (h *homeAssistant) setSynced(now, lastSync time.Time) {
	h.server.SetBinarySensor(timeSynced, !lastSync.IsZero() && now.Sub(lastSync) < syncedFor)
}

// updateSignal reads the Wi-Fi signal once a minute and sends it when it
// changed by 3 dB: it wanders by a few dB from one reading to the next.
func (h *homeAssistant) updateSignal(now time.Time, read func() (int, bool)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.signalRead.IsZero() && now.Sub(h.signalRead) < signalEvery {
		return
	}
	h.signalRead = now
	dbm, ok := read()
	if !ok || h.signal != 0 && abs(dbm-h.signal) < signalChange {
		return
	}
	h.signal = dbm
	h.server.SetSensor(signalSensor, float32(dbm))
}

func abs(n int) int { return max(n, -n) }

func (h *homeAssistant) entities() []esphome.Entity {
	list := append(slices.Clone(entities), h.nightLight)
	for _, n := range h.numbers {
		list = append(list, n)
	}
	for _, s := range h.selects {
		list = append(list, s)
	}
	list = append(list, h.warning)
	for _, s := range h.slots {
		list = append(list, s.time, s.on, s.repeat, s.silent)
	}
	return append(list, h.media)
}

// resize keeps the entities of the slots that stay, so that their pointers,
// and with them the server's list, stay the same.
func (h *homeAssistant) resize(slots int) {
	for n := len(h.slots); n < slots; n++ {
		h.slots = append(h.slots, alarmSlot{
			time:   &esphome.Time{ID: fmt.Sprintf("alarm_%d_time", n+1), Name: fmt.Sprintf("Alarm %d time", n+1), Set: h.setAlarmTime(n)},
			on:     &esphome.Switch{ID: fmt.Sprintf("alarm_%d", n+1), Name: fmt.Sprintf("Alarm %d", n+1), Set: h.setAlarmOn(n)},
			repeat: &esphome.Select{ID: fmt.Sprintf("alarm_%d_repeat", n+1), Name: fmt.Sprintf("Alarm %d repeat", n+1), Options: repeatOptions, Set: h.setAlarmRepeat(n)},
			silent: &esphome.Switch{ID: fmt.Sprintf("alarm_%d_silent", n+1), Name: fmt.Sprintf("Alarm %d silent", n+1), Set: h.setAlarmSilent(n)},
		})
	}
	h.slots = h.slots[:slots]
}

// setControls sends the state of every control, from the main loop each
// round: whatever changed a setting, the web UI, the buttons, the file or
// Home Assistant itself, Home Assistant gets the result. Only a round with
// a change does the work. A changed number of alarm slots changes the
// entities.
func (h *homeAssistant) setControls(s settings.Settings, lightOn bool, warning string) {
	// The buttons and a ringing alarm change c.s.Alarms in place.
	s.Alarms = slices.Clone(s.Alarms)
	now := controlStates{s, lightOn, warning}
	if reflect.DeepEqual(now, h.pushed) {
		return
	}
	h.pushed = now
	if len(s.Alarms) != len(h.slots) {
		h.resize(len(s.Alarms))
		h.server.SetEntities(h.entities()...)
		log.Printf("home assistant: %d alarm slots, Home Assistant reconnects to list them", len(s.Alarms))
	}
	h.server.SetLight(h.nightLight, lightOn, float32(s.NightLightLevel)/settings.MaxNightLightLevel)
	values := settings.Values(s)
	for _, n := range h.numbers {
		v, _ := strconv.ParseFloat(values[n.ID], 32)
		h.server.SetNumber(n, float32(v))
	}
	for _, sel := range h.selects {
		h.server.SetSelect(sel, values[sel.ID])
	}
	h.server.SetText(h.warning, warning)
	for n, a := range s.Alarms {
		slot := h.slots[n]
		h.server.SetTime(slot.time, a.Time.Hour(), a.Time.Minute())
		h.server.SetSwitch(slot.on, a.Enabled)
		h.server.SetSelect(slot.repeat, repeatOption(a.Repeat))
		h.server.SetSwitch(slot.silent, a.Silent)
	}
}

// repeatOption names a repeat rule; a set of days that is none of the rules
// is custom.
func repeatOption(d settings.Days) string {
	name, _ := d.MarshalText()
	if slices.Contains(repeatOptions, string(name)) {
		return string(name)
	}
	return "custom"
}

// command passes a change from Home Assistant to the main loop, which checks
// it like a form from the web UI. A refused change changes nothing, so Home
// Assistant, which waits for the clock's state, keeps showing the real one.
// Commands are taken at most every 50 ms, so a client that floods them
// cannot keep the main loop busy.
func (h *homeAssistant) command(what string, r request) {
	h.cmdMu.Lock()
	defer h.cmdMu.Unlock()
	time.Sleep(time.Until(h.lastCmd.Add(commandEvery)))
	h.lastCmd = time.Now()
	r.homeAssistant = true
	if problems := h.apply(r); problems != nil {
		log.Printf("home assistant: %s refused: %s", what, strings.Join(problems, "; "))
		return
	}
	log.Printf("home assistant: %s", what)
}

func changeSetting(key, value string) func(settings.Settings) (settings.Settings, []string) {
	return func(s settings.Settings) (settings.Settings, []string) {
		return settings.Apply(s, map[string]string{key: value})
	}
}

func (h *homeAssistant) settingNumber(key, name, unit string, lowest, highest, step float32) *esphome.Number {
	n := &esphome.Number{ID: key, Name: name, Unit: unit, Min: lowest, Max: highest, Step: step, Config: true}
	n.Set = func(v float32) {
		value := strconv.FormatFloat(float64(v), 'g', -1, 32)
		h.command(key+" "+value, request{change: changeSetting(key, value)})
	}
	return n
}

func (h *homeAssistant) settingSelect(key, name string, options []string) *esphome.Select {
	s := &esphome.Select{ID: key, Name: name, Options: options, Config: true}
	s.Set = func(option string) { h.command(key+" "+option, request{change: changeSetting(key, option)}) }
	return s
}

func (h *homeAssistant) setMedia(state esphome.MediaState, volume int, muted bool) {
	h.server.SetMediaPlayer(h.media, state, float32(volume)/settings.MaxVolume, muted)
}

// mediaCommand passes a command to the media player; a volume goes to
// media_volume, Home Assistant's 0 to 1 onto 1 to 10.
func (h *homeAssistant) mediaCommand(m esphome.MediaCommand) {
	r := request{media: &m}
	what := "media player"
	step := map[int]int{esphome.MediaVolumeUp: 1, esphome.MediaVolumeDown: -1}[m.Command]
	switch {
	case m.HasVolume:
		volume := strconv.Itoa(min(max(int(math.Round(float64(m.Volume)*settings.MaxVolume)), settings.MinVolume), settings.MaxVolume))
		r.change = changeSetting("media_volume", volume)
		what += " volume " + volume
	case m.HasCommand && step != 0:
		r.change = func(s settings.Settings) (settings.Settings, []string) {
			return settings.Apply(s, map[string]string{"media_volume": strconv.Itoa(min(max(s.MediaVolume+step, settings.MinVolume), settings.MaxVolume))})
		}
		what += " volume step"
	}
	if m.URL != "" {
		what += " " + map[bool]string{true: "announce", false: "play"}[m.Announcement] + " " + redact(m.URL)
	} else if m.HasCommand && step == 0 {
		what += " " + map[int]string{esphome.MediaPlay: "play", esphome.MediaPause: "pause", esphome.MediaStop: "stop",
			esphome.MediaMute: "mute", esphome.MediaUnmute: "unmute", esphome.MediaToggle: "toggle"}[m.Command]
	}
	h.command(what, r)
}

// setNightLight is the night light of holding minus: on and off switch it,
// and the brightness is night_light_level.
func (h *homeAssistant) setNightLight(on *bool, brightness *float32) {
	var r request
	what := "night light"
	if brightness != nil {
		level := strconv.FormatFloat(math.Round(float64(*brightness)*settings.MaxNightLightLevel), 'g', -1, 64)
		r.change = changeSetting("night_light_level", level)
		what += " level " + level
	}
	if on != nil {
		r.nightLight = on
		what += " " + onOff(*on)
	}
	if r.change != nil || r.nightLight != nil {
		h.command(what, r)
	}
}

// changeAlarm changes slot n, which may have gone since Home Assistant
// listed it.
func changeAlarm(n int, edit func(*settings.Alarm) error) func(settings.Settings) (settings.Settings, []string) {
	return func(s settings.Settings) (settings.Settings, []string) {
		if n >= len(s.Alarms) {
			return s, []string{fmt.Sprintf("there is no alarm %d", n+1)}
		}
		s.Alarms = slices.Clone(s.Alarms)
		if err := edit(&s.Alarms[n]); err != nil {
			return s, []string{err.Error()}
		}
		return s, nil
	}
}

// setAlarmTime checks the time as the alarms page does, as HH:MM, so an
// hour of 24 or more is refused.
func (h *homeAssistant) setAlarmTime(n int) func(hour, minute uint64) {
	return func(hour, minute uint64) {
		hhmm := fmt.Sprintf("%02d:%02d", hour, minute)
		h.command(fmt.Sprintf("alarm %d time %s", n+1, hhmm), request{change: changeAlarm(n, func(a *settings.Alarm) error {
			return a.Time.UnmarshalText([]byte(hhmm))
		})})
	}
}

func (h *homeAssistant) setAlarmOn(n int) func(on bool) {
	return func(on bool) {
		h.command(fmt.Sprintf("alarm %d %s", n+1, onOff(on)), request{change: changeAlarm(n, func(a *settings.Alarm) error {
			a.Enabled = on
			return nil
		})})
	}
}

func (h *homeAssistant) setAlarmSilent(n int) func(on bool) {
	return func(on bool) {
		h.command(fmt.Sprintf("alarm %d silent %s", n+1, onOff(on)), request{change: changeAlarm(n, func(a *settings.Alarm) error {
			a.Silent = on
			return nil
		})})
	}
}

// setAlarmRepeat takes the named rules. Custom sets of weekdays are made in
// the web UI, so choosing custom changes nothing.
func (h *homeAssistant) setAlarmRepeat(n int) func(option string) {
	return func(option string) {
		h.command(fmt.Sprintf("alarm %d repeat %s", n+1, option), request{change: changeAlarm(n, func(a *settings.Alarm) error {
			if option == "custom" {
				return errors.New("custom weekdays are set on the alarms page of the web UI")
			}
			return a.Repeat.UnmarshalText([]byte(option))
		})})
	}
}

// states asks Home Assistant for the weather entity, with the attributes
// the clock reads, and the alert entity, and gives what it sent. A change
// makes Home Assistant reconnect, because it asks for the list only then.
func (h *homeAssistant) states(weatherEntity, alertEntity string) (map[esphome.Subscription]string, bool) {
	var subs []esphome.Subscription
	if weatherEntity != "" {
		for _, a := range weather.HomeAssistantAttributes {
			subs = append(subs, esphome.Subscription{EntityID: weatherEntity, Attribute: a})
		}
	}
	if alert := (esphome.Subscription{EntityID: alertEntity}); alertEntity != "" && !slices.Contains(subs, alert) {
		subs = append(subs, alert)
	}
	if !slices.Equal(subs, h.subs) {
		h.subs = subs
		h.server.SetSubscriptions(subs...)
		log.Printf("home assistant: asking for %d states (weather %q, alerts %q), Home Assistant reconnects to get the list", len(subs), weatherEntity, alertEntity)
	}
	return h.server.HomeAssistantStates()
}

type homeAssistantView struct {
	Paired  bool
	Until   time.Time
	Clients []string
}

func (h *homeAssistant) view() homeAssistantView {
	h.mu.Lock()
	defer h.mu.Unlock()
	return homeAssistantView{Paired: h.key != nil, Until: h.until, Clients: h.server.Clients()}
}

// wlanMAC is the Wi-Fi interface's address, the clock's unique id in Home
// Assistant, in capitals with colons as ESPHome sends it.
func wlanMAC() string {
	ifi, err := net.InterfaceByName("wlan0")
	if err != nil {
		return ""
	}
	return strings.ToUpper(ifi.HardwareAddr.String())
}

func homeAssistantDevice(name, mac string) esphome.Device {
	return esphome.Device{Name: name, MAC: mac, Version: buildDate, Model: "Smart Clock Essential", Manufacturer: "Lenovo", WebPort: 80}
}

func (w *webUI) homeAssistantPage(rw http.ResponseWriter, r *http.Request) {
	var problems []string
	var posted map[string]string
	switch r.URL.Path {
	case "/homeassistant/pair":
		if err := w.ha.pair(time.Now()); err != nil {
			problems = []string{err.Error()}
		}
	case "/homeassistant/unpair":
		w.ha.unpair("unpaired in the web UI")
	case "/homeassistant/wakeword":
		problems = w.addWakeWordForm(r)
	case "/homeassistant/wakeword/remove":
		problems = w.removeWakeWordForm(r.PostFormValue("id"))
	case "/homeassistant/weather":
		r.ParseForm()
		changes := map[string]string{}
		for _, key := range []string{"weather_entity", "alert_entity"} {
			changes[key] = strings.ToLower(strings.TrimSpace(r.PostForm.Get(key)))
		}
		problems = w.apply(request{change: func(s settings.Settings) (settings.Settings, []string) { return settings.Apply(s, changes) }})
		posted = changes
	}
	if r.Method == http.MethodPost && problems == nil {
		http.Redirect(rw, r, "/homeassistant", http.StatusSeeOther)
		return
	}
	if problems != nil {
		rw.WriteHeader(http.StatusBadRequest)
	}
	full := w.status.Load()
	st := full.Settings
	v := w.ha.view()
	data := map[string]any{"Errors": problems, "Paired": v.Paired, "Clients": v.Clients, "Host": st.DeviceName + ".local",
		"WeatherEntity": st.WeatherEntity, "AlertEntity": st.AlertEntity, "WakeWord": wakeWordNote()}
	data["AddedWakeWords"], _ = loadWakeModels(addedWakeDir)
	if posted != nil {
		data["WeatherEntity"], data["AlertEntity"] = posted["weather_entity"], posted["alert_entity"]
	} else {
		data["WeatherNote"], data["AlertNote"] = feedNotes(full, time.Now())
	}
	if !v.Until.IsZero() {
		layout := "15:04"
		if st.TimeFormat == "12h" {
			layout = "3:04 PM"
		}
		minutes := int(math.Ceil(time.Until(v.Until).Minutes()))
		data["Until"] = fmt.Sprintf("%s, %d minute%s from now", v.Until.In(st.Zone).Format(layout), minutes, plural(minutes))
	}
	render(rw, "homeassistant", data)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
