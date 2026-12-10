package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"smart-clock-cfw/internal/esphome"
	"smart-clock-cfw/internal/settings"
)

func wakeDirs(t *testing.T) {
	dir := t.TempDir()
	paths := [3]string{wakeHelperPath, wakeModelsDir, addedWakeDir}
	t.Cleanup(func() { wakeHelperPath, wakeModelsDir, addedWakeDir = paths[0], paths[1], paths[2] })
	wakeModelsDir, addedWakeDir = filepath.Join(dir, "wakeword-models"), filepath.Join(dir, "wake-words")
	os.MkdirAll(wakeModelsDir, 0o755)
	writeManifest(t, wakeModelsDir, "okay_nabu", "Okay Nabu", 0.85, 10)
	t.Setenv("FAKE_WAKEWORD", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	wakeHelperPath = exe
}

func manifestFor(phrase string, step int) []byte {
	return fmt.Appendf(nil, `{"type": "micro", "wake_word": %q, "author": "someone", "model": "elsewhere/x.tflite", "trained_languages": ["en"], "version": 2,
		"micro": {"probability_cutoff": 0.9, "feature_step_size": %d, "sliding_window_size": 5, "tensor_arena_size": 30000}}`, phrase, step)
}

func added(t *testing.T) []string {
	t.Helper()
	entries, _ := os.ReadDir(addedWakeDir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestAddWakeWord(t *testing.T) {
	wakeDirs(t)
	ctx := context.Background()
	stages := filepath.Join(filepath.Dir(addedWakeDir), ".wake-add*")
	os.Mkdir(filepath.Join(filepath.Dir(addedWakeDir), ".wake-add123"), 0o755)
	for _, c := range []struct {
		id       string
		manifest []byte
		model    string
		problem  string
	}{
		{"../evil", manifestFor("Evil", 10), "model", "cannot be a wake word id"},
		{"bad id", manifestFor("Bad", 10), "model", "cannot be a wake word id"},
		{"okay_nabu", manifestFor("Another", 10), "model", "installed already"},
		{"nabu2", manifestFor("okay nabu", 10), "model", "installed already"},
		{"slow", manifestFor("Slow", 20), "model", "feature step 20"},
		{"v1", []byte(`{"type": "micro", "wake_word": "Old", "model": "v1.tflite", "version": 1}`), "model", "not a version 2"},
		{"text", []byte("not json"), "model", "the manifest"},
		{"null", []byte("null"), "model", "not a JSON object"},
		{"list", []byte("[1]"), "model", "the manifest"},
		{"broken", manifestFor("Broken", 10), "crash", "cannot load the model"},
	} {
		err := addWakeWord(ctx, c.id, c.manifest, []byte(c.model))
		if err == nil || !strings.Contains(err.Error(), c.problem) {
			t.Errorf("%s: %v, want %q", c.id, err, c.problem)
		}
	}
	if names, _ := filepath.Glob(stages); len(added(t)) != 0 || len(names) != 0 {
		t.Errorf("refused models left %q %q", added(t), names)
	}

	if err := addWakeWord(ctx, "hey_clock", manifestFor("Hey Clock", 10), []byte("model")); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	data, _ := os.ReadFile(filepath.Join(addedWakeDir, "hey_clock.json"))
	if json.Unmarshal(data, &m) != nil || m["model"] != "hey_clock.tflite" || m["author"] != "someone" {
		t.Errorf("manifest %s", data)
	}
	models, err := allWakeModels()
	if err != nil || len(models) != 2 || models[1].ID != "hey_clock" || models[1].Path != filepath.Join(addedWakeDir, "hey_clock.tflite") {
		t.Errorf("models %+v %v", models, err)
	}
	if err := addWakeWord(ctx, "hey_clock", manifestFor("Hey Clock", 10), []byte("model")); err == nil {
		t.Error("an added wake word was replaced")
	}

	os.WriteFile(filepath.Join(addedWakeDir, "okay_nabu.json"), bytes.Replace(manifestFor("Mine", 10), []byte("elsewhere/"), nil, 1), 0o644)
	os.WriteFile(filepath.Join(addedWakeDir, "x.tflite"), []byte("model"), 0o644)
	models, err = allWakeModels()
	if err == nil || !strings.Contains(err.Error(), "okay_nabu.json: left out") || len(models) != 2 || models[0].Path != filepath.Join(wakeModelsDir, "okay_nabu.tflite") {
		t.Errorf("an added model with a built-in id: %+v %v", models, err)
	}
	os.Remove(filepath.Join(addedWakeDir, "okay_nabu.json"))
	os.Remove(filepath.Join(addedWakeDir, "x.tflite"))

	for _, id := range []string{"okay_nabu", "../wakeword-models/okay_nabu", "gone"} {
		if removeWakeWord(id) == nil {
			t.Errorf("removed %s", id)
		}
	}
	if err := removeWakeWord("hey_clock"); err != nil || len(added(t)) != 0 {
		t.Errorf("remove: %v, left %q", err, added(t))
	}
	if models, _ := loadWakeModels(wakeModelsDir); len(models) != 1 {
		t.Error("the built-in model is gone")
	}
}

func TestFetchWakeWord(t *testing.T) {
	wakeDirs(t)
	manifest, model := manifestFor("Hey Clock", 10), []byte("model bytes")
	sum := sha256.Sum256(model)
	hash := hex.EncodeToString(sum[:])
	mux := http.NewServeMux()
	mux.HandleFunc("/api/esphome/wake_words/{name}", func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("name") {
		case "hey_clock.json", "stall.json", "big.json", "moved.json":
			w.Write(manifest)
		case "hey_clock.tflite":
			w.Write(model)
		case "big.tflite":
			w.Write(append(model, 'x'))
		case "stall.tflite":
			w.Write(model[:3])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "moved.tflite":
			http.Redirect(w, r, "/api/esphome/wake_words/hey_clock.tflite", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	u, _ := url.Parse(server.URL)
	local := netip.MustParseAddr("127.0.0.1")
	offer := func(id, host string) esphome.ExternalWakeWord {
		return esphome.ExternalWakeWord{WakeWord: esphome.WakeWord{ID: id, Phrase: "Hey Clock"}, Type: "micro", Size: int64(len(model)), Hash: hash,
			URL: "http://" + host + "/api/esphome/wake_words/" + id + ".json"}
	}
	for _, c := range []struct {
		w       esphome.ExternalWakeWord
		from    netip.Addr
		problem string
	}{
		{offer("hey_clock", u.Host), netip.MustParseAddr("192.0.2.1"), "deadline exceeded"},
		{func() esphome.ExternalWakeWord {
			w := offer("hey_clock", u.Host)
			w.Hash = strings.Repeat("0", 64)
			return w
		}(), local, "not the 11 bytes"},
		{func() esphome.ExternalWakeWord { w := offer("hey_clock", u.Host); w.Size = maxWakeModel + 1; return w }(), local, "the clock takes up to"},
		{func() esphome.ExternalWakeWord {
			w := offer("hey_clock", u.Host)
			w.URL = "file:///etc/passwd.json"
			return w
		}(), local, "cannot use the URL"},
		{offer("big", u.Host), local, "larger than 11 bytes"},
		{offer("moved", u.Host), local, "redirected"},
		{offer("stall", u.Host), local, "deadline exceeded"},
		{offer("missing", u.Host), local, "404"},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		start := time.Now()
		err := fetchWakeWord(ctx, c.w, c.from)
		cancel()
		if err == nil || !strings.Contains(err.Error(), c.problem) || time.Since(start) > time.Second {
			t.Errorf("%s from %s: %v after %s, want %q", c.w.URL, c.from, err, time.Since(start), c.problem)
		}
	}
	if names := added(t); len(names) != 0 {
		t.Errorf("refused downloads left %q", names)
	}

	if err := fetchWakeWord(context.Background(), offer("hey_clock", "192.0.2.1:"+u.Port()), local); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(addedWakeDir, "hey_clock.tflite")); !bytes.Equal(got, model) {
		t.Errorf("model %q", got)
	}
	if models, err := allWakeModels(); err != nil || len(models) != 2 || models[1].ID != "hey_clock" {
		t.Errorf("models %+v %v", models, err)
	}
	server.Close()
	if err := fetchWakeWord(context.Background(), offer("hey_clock", u.Host), local); err != nil {
		t.Errorf("an installed wake word: %v", err)
	}
}

func TestWakeWordPage(t *testing.T) {
	wakeDirs(t)
	ui := testUI(t, true)
	ui.ha, _, _ = newTestHomeAssistant(t)
	h := ui.handler()
	cookie := loginCookie(t, ui)
	upload := func(name string, manifest, model []byte) *httptest.ResponseRecorder {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		part, _ := form.CreateFormFile("manifest", name)
		part.Write(manifest)
		part, _ = form.CreateFormFile("model", "anything.tflite")
		part.Write(model)
		form.Close()
		r := httptest.NewRequest("POST", "/homeassistant/wakeword", &body)
		r.Header.Set("Content-Type", form.FormDataContentType())
		r.AddCookie(cookie)
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, r)
		return rw
	}
	if rw := upload("hey_clock.json", manifestFor("Hey Clock", 10), make([]byte, maxWakeModel+1)); rw.Code != http.StatusBadRequest || !strings.Contains(rw.Body.String(), "larger than") {
		t.Errorf("a large model: %d", rw.Code)
	}
	if rw := upload("okay_nabu.json", manifestFor("Okay Nabu", 10), []byte("model")); rw.Code != http.StatusBadRequest || !strings.Contains(rw.Body.String(), "installed already") {
		t.Errorf("a built-in id: %d %s", rw.Code, rw.Body)
	}
	if rw := upload("hey_clock.json", manifestFor("Hey Clock", 10), []byte("model")); rw.Code != http.StatusSeeOther {
		t.Errorf("add: %d %s", rw.Code, rw.Body)
	}
	body := serve(h, "GET", "/homeassistant", nil, cookie).Body.String()
	if !strings.Contains(body, "Okay Nabu, Hey Clock") || !strings.Contains(body, `<dt>Hey Clock</dt><dd>added as hey_clock <button class="plain" name="id" value="hey_clock">`) {
		t.Errorf("page:\n%s", body)
	}
	if rw := serve(h, "POST", "/homeassistant/wakeword/remove", url.Values{"id": {"okay_nabu"}}, cookie); rw.Code != http.StatusBadRequest || !strings.Contains(rw.Body.String(), "no added wake word") {
		t.Errorf("removing a built-in wake word: %d", rw.Code)
	}
	ui.apply(request{change: func(s settings.Settings) (settings.Settings, []string) {
		s.WakeWords = []string{"okay_nabu", "hey_clock"}
		return s, nil
	}})
	if rw := serve(h, "POST", "/homeassistant/wakeword/remove", url.Values{"id": {"hey_clock"}}, cookie); rw.Code != http.StatusSeeOther || len(added(t)) != 0 {
		t.Errorf("remove: %d, left %q", rw.Code, added(t))
	}
	if active := ui.status.Load().Settings.WakeWords; !slices.Equal(active, []string{"okay_nabu"}) {
		t.Errorf("active after the removal: %q", active)
	}
}
