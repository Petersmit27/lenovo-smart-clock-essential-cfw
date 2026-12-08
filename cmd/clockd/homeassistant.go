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
	"strings"
	"sync"
	"time"

	"smart-clock-cfw/internal/buttons"
	"smart-clock-cfw/internal/esphome"
	"smart-clock-cfw/internal/mdns"
	"smart-clock-cfw/internal/settings"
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
)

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
	timeSynced   = &esphome.BinarySensor{ID: "time_synced", Name: "Time synced", Diagnostic: true}
	signalSensor = &esphome.Sensor{ID: "wifi_signal", Name: "Wi-Fi signal", Unit: "dBm", DeviceClass: "signal_strength", StateClass: esphome.StateClassMeasurement, Diagnostic: true}
	entities     = []esphome.Entity{illuminance, muteSwitch, buttonEvents[buttons.Alarm], buttonEvents[buttons.Play],
		buttonEvents[buttons.Plus], buttonEvents[buttons.Minus], tapEvent, alarmEvent, alarmRinging, timeSynced, signalSensor}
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
}

type homeAssistantFile struct {
	Key string `json:"noise_psk"`
}

func loadHomeAssistant(path, addr string, device esphome.Device) *homeAssistant {
	h := &homeAssistant{path: path, addr: addr, device: device, server: esphome.New(device, entities...)}
	h.server.Debugf = debugf
	h.server.OnKey = h.provisioned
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

func (h *homeAssistant) alarm(what string) { h.server.Fire(alarmEvent, what) }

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
	switch r.URL.Path {
	case "/homeassistant/pair":
		if err := w.ha.pair(time.Now()); err != nil {
			problems = []string{err.Error()}
		}
	case "/homeassistant/unpair":
		w.ha.unpair("unpaired in the web UI")
	}
	if r.Method == http.MethodPost && problems == nil {
		http.Redirect(rw, r, "/homeassistant", http.StatusSeeOther)
		return
	}
	if problems != nil {
		rw.WriteHeader(http.StatusBadRequest)
	}
	st := w.status.Load().Settings
	v := w.ha.view()
	data := map[string]any{"Errors": problems, "Paired": v.Paired, "Clients": v.Clients, "Host": st.DeviceName + ".local"}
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
