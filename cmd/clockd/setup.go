package main

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"smart-clock-cfw/internal/wifi"
)

// runSetup runs the setup hotspot from each start until the configuration
// at conf has a network and the clock is connected. It first stops a hotspot
// that a killed clockd left running.
func runSetup(conf string, start <-chan struct{}, done chan<- struct{}) {
	if err := wifi.Hotspot(false); err != nil {
		log.Printf("setup hotspot: %v", err)
	}
	for range start {
		log.Printf("setup hotspot %s starting", wifi.HotspotName)
		failing := false
		for {
			logFailure(&failing, "setup hotspot", wifi.Hotspot(true))
			time.Sleep(5 * time.Second)
			if wifi.Configured(conf) && wifi.Connected() {
				break
			}
		}
		if err := wifi.Hotspot(false); err != nil {
			log.Printf("setup hotspot: %v", err)
		}
		log.Printf("setup done: connected, setup hotspot stopped")
		done <- struct{}{}
	}
}

// wifiPage saves a network and then starts the setup, so that the hotspot
// runs until the clock is connected to the new network.
func (w *webUI) wifiPage(rw http.ResponseWriter, r *http.Request) {
	ssid := r.PostFormValue("ssid")
	country := wifi.Country(w.wifiConf)
	var problems []string
	saved := false
	if r.Method == http.MethodPost {
		country = strings.ToUpper(strings.TrimSpace(r.PostFormValue("country")))
		if err := wifi.Save(w.wifiConf, ssid, r.PostFormValue("password"), country); err != nil {
			problems = []string{err.Error()}
			rw.WriteHeader(http.StatusBadRequest)
		} else {
			saved = true
			log.Printf("Wi-Fi network changed in the web UI")
			w.apply(request{startSetup: true})
		}
	}
	st := wifi.Status()
	network := "not connected (" + st["wpa_state"] + ")"
	if st["wpa_state"] == "COMPLETED" {
		network = st["ssid"]
	}
	rows := []row{
		{"network", "Network", network},
		{"wifi", "Signal", wifiSignal()},
		{"address", "Address", st["ip_address"]},
	}
	render(rw, "wifi", map[string]any{"Rows": rows, "SSID": ssid, "Country": country, "Errors": problems, "Saved": saved})
}

// networksJSON scans for networks, which takes a few seconds, so the page
// asks for it after it has loaded.
func (w *webUI) networksJSON(rw http.ResponseWriter, r *http.Request) {
	type network struct {
		SSID   string `json:"ssid"`
		Signal int    `json:"signal"`
		Word   string `json:"word"`
	}
	networks := []network{}
	for _, n := range w.scan() {
		networks = append(networks, network{n.SSID, n.Signal, signalWord(n.Signal)})
	}
	rw.Header().Set("Content-Type", "application/json")
	json.NewEncoder(rw).Encode(networks)
}
