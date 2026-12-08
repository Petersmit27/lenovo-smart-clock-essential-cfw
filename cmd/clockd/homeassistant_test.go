package main

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"smart-clock-cfw/internal/wifi"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func newTestHomeAssistant(t *testing.T) (*homeAssistant, string, string) {
	t.Helper()
	path, addr := filepath.Join(t.TempDir(), "homeassistant.json"), freeAddr(t)
	h := loadHomeAssistant(path, addr, homeAssistantDevice("luna", "AA:BB:CC:00:11:22"))
	t.Cleanup(h.server.Close)
	return h, path, addr
}

func portOpen(addr string) bool {
	c, err := net.Dial("tcp", addr)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func txt(h *homeAssistant) string {
	services := h.services()
	if len(services) == 0 {
		return ""
	}
	return strings.Join(services[0].Text, " ")
}

func TestPairingWindow(t *testing.T) {
	h, path, addr := newTestHomeAssistant(t)
	now := time.Now()
	if h.tick(now) || portOpen(addr) || txt(h) != "" {
		t.Fatal("an unpaired clock without a window listens or announces")
	}

	if err := h.pair(now); err != nil {
		t.Fatal(err)
	}
	if !h.tick(now.Add(pairWindow-time.Second)) || !portOpen(addr) {
		t.Error("no window after pair")
	}
	if got := txt(h); got != "version="+buildDate+" mac=aabbcc001122 network=wifi api_encryption_supported=Noise_NNpsk0_25519_ChaChaPoly_SHA256 api_provisioning=zero-psk" {
		t.Errorf("TXT in the window: %s", got)
	}
	if h.tick(now.Add(pairWindow)) || portOpen(addr) || txt(h) != "" {
		t.Error("the window outlived its 5 minutes")
	}
	if err := h.provisioned(bytes.Repeat([]byte{1}, 32)); err == nil {
		t.Error("a key was taken after the window closed")
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("a key file without pairing")
	}

	h.pair(now)
	key := bytes.Repeat([]byte{7}, 32)
	if err := h.provisioned(key); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	data, _ := os.ReadFile(path)
	if err != nil || info.Mode().Perm() != 0o600 || string(data) != "{\n  \"noise_psk\": \"BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc=\"\n}\n" {
		t.Errorf("key file %v %v %q", info.Mode(), err, data)
	}
	if h.tick(now) || !h.view().Paired || !strings.HasSuffix(txt(h), "network=wifi api_encryption=Noise_NNpsk0_25519_ChaChaPoly_SHA256") {
		t.Errorf("paired: %s", txt(h))
	}
	if h.pair(now) == nil {
		t.Error("a paired clock opened a window")
	}
	if h.provisioned(bytes.Repeat([]byte{2}, 32)) == nil {
		t.Error("a paired clock took another key")
	}

	h.server.Close()
	again := loadHomeAssistant(path, addr, homeAssistantDevice("luna", "AA:BB:CC:00:11:22"))
	t.Cleanup(again.server.Close)
	if !again.view().Paired || !bytes.Equal(again.key, key) || !portOpen(addr) {
		t.Error("the key was not loaded at start")
	}

	again.unpair("reset")
	if _, err := os.Stat(path); err == nil || again.view().Paired || portOpen(addr) || txt(again) != "" {
		t.Error("unpair left the key, the port or the announcement")
	}
}

func TestBadKeyFile(t *testing.T) {
	for _, bad := range []string{`{"noise_psk": "c2hvcnQ="}`, "", "{", `{"noise_psk": "!!"}`} {
		path, addr := filepath.Join(t.TempDir(), "homeassistant.json"), freeAddr(t)
		os.WriteFile(path, []byte(bad), 0o600)
		h := loadHomeAssistant(path, addr, homeAssistantDevice("luna", ""))
		t.Cleanup(h.server.Close)
		if h.view().Paired || portOpen(addr) {
			t.Errorf("%q counts as paired", bad)
		}
	}
}

func TestLightRate(t *testing.T) {
	h, _, _ := newTestHomeAssistant(t)
	now := time.Now()
	var sent []float32
	for i, lux := range []float64{1.04, 1.2, 1.3, 1.4, 0, 0.1, 30, 32, 34} {
		h.setLight(now.Add(time.Duration(i)*lightEvery), lux)
		sent = append(sent, h.light)
	}
	h.setLight(now.Add(9*lightEvery), 5)
	h.setLight(now.Add(9*lightEvery+time.Second), 6)
	if want := []float32{1, 1.2, 1.2, 1.4, 0, 0, 30, 30, 34}; !slices.Equal(sent, want) || h.light != 5 {
		t.Errorf("sent %v then %v, want %v then 5 and not 6 a second later", sent, h.light, want)
	}
}

func TestHomeAssistantPage(t *testing.T) {
	ui := testUI(t, true)
	ui.ha, _, _ = newTestHomeAssistant(t)
	h := ui.handler()
	if rw := serve(h, "GET", "/homeassistant", nil, nil); rw.Code != http.StatusSeeOther {
		t.Errorf("without a login: %d", rw.Code)
	}
	cookie := loginCookie(t, ui)
	rw := serve(h, "GET", "/homeassistant", nil, cookie)
	if body := rw.Body.String(); rw.Code != 200 || !strings.Contains(body, "Not paired") || !strings.Contains(body, `action="/homeassistant/pair"`) ||
		!strings.Contains(body, `<a href="/homeassistant" aria-current="page">`) {
		t.Errorf("%d\n%s", rw.Code, body)
	}

	rw = serve(h, "POST", "/homeassistant/pair", nil, cookie)
	if rw.Code != http.StatusSeeOther || rw.Header().Get("Location") != "/homeassistant" {
		t.Errorf("pair: %d %s", rw.Code, rw.Header().Get("Location"))
	}
	body := serve(h, "GET", "/homeassistant", nil, cookie).Body.String()
	if !strings.Contains(body, "Waiting for Home Assistant") || !strings.Contains(body, "5 minutes from now") || !strings.Contains(body, "enter luna.local as the host") {
		t.Errorf("in the window:\n%s", body)
	}

	ui.ha.provisioned(bytes.Repeat([]byte{7}, 32))
	body = serve(h, "GET", "/homeassistant", nil, cookie).Body.String()
	if !strings.Contains(body, "<dt>Connected now</dt><dd>no</dd>") || !strings.Contains(body, `action="/homeassistant/unpair"`) {
		t.Errorf("paired:\n%s", body)
	}
	if rw := serve(h, "POST", "/homeassistant/pair", nil, cookie); rw.Code != http.StatusBadRequest || !strings.Contains(rw.Body.String(), "already paired") {
		t.Errorf("pair while paired: %d", rw.Code)
	}

	serve(h, "POST", "/homeassistant/unpair", nil, cookie)
	if ui.ha.view().Paired || !strings.Contains(serve(h, "GET", "/homeassistant", nil, cookie).Body.String(), "Not paired") {
		t.Error("still paired after Unpair")
	}

	r := httptest.NewRequest("POST", "/homeassistant/pair", nil)
	r.AddCookie(cookie)
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: wifi.HotspotAddr, Port: 80}))
	r.Host = wifi.HotspotAddr.String()
	rw = httptest.NewRecorder()
	h.ServeHTTP(rw, r)
	if rw.Code != http.StatusSeeOther || rw.Header().Get("Location") != "/wifi" || ui.ha.tick(time.Now()) {
		t.Errorf("pair from the hotspot: %d %s", rw.Code, rw.Header().Get("Location"))
	}
}
