package main

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"smart-clock-cfw/internal/esphome"
	"smart-clock-cfw/internal/settings"
)

// TestMain runs the test binary as a fake wake word helper when
// FAKE_WAKEWORD is set: it says ready, reports okay_nabu for a chunk that
// starts with 1000, exits with status 3 for -1, and stops reading for 2.
// It crashes on a model file that says crash.
func TestMain(m *testing.M) {
	if os.Getenv("FAKE_WAKEWORD") == "" {
		os.Exit(m.Run())
	}
	if len(os.Args) > 1 {
		if model, _ := os.ReadFile(os.Args[1]); string(model) == "crash" {
			fmt.Fprintln(os.Stderr, "crashing on purpose")
			os.Exit(2)
		}
	}
	fmt.Println("ready")
	in := bufio.NewReader(os.Stdin)
	chunk := make([]byte, 2*chunkSamples)
	for {
		if _, err := io.ReadFull(in, chunk); err != nil {
			os.Exit(0)
		}
		switch int16(binary.LittleEndian.Uint16(chunk)) {
		case 1000:
			fmt.Println("okay_nabu 0.990 1.00")
		case -1:
			fmt.Fprintln(os.Stderr, "failing on purpose")
			os.Exit(3)
		case 2:
			time.Sleep(time.Hour)
		}
	}
}

func fakeHelper(t *testing.T) *wakeHelper {
	t.Setenv("FAKE_WAKEWORD", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h := newWakeHelper(exe)
	go h.run()
	t.Cleanup(h.close)
	return h
}

func chunkOf(v int16) []int16 {
	c := make([]int16, chunkSamples)
	c[0] = v
	return c
}

func waitRunning(t *testing.T, h *wakeHelper, running bool) {
	t.Helper()
	for start := time.Now(); h.running.Load() != running; time.Sleep(5 * time.Millisecond) {
		if time.Since(start) > 5*time.Second {
			t.Fatalf("helper running %t, want %t", h.running.Load(), running)
		}
	}
}

// detect retries, because a helper that is starting drops the audio.
func detect(t *testing.T, h *wakeHelper) {
	t.Helper()
	for start := time.Now(); time.Since(start) < 5*time.Second; {
		h.listen(chunkOf(1000))
		select {
		case d := <-h.detections:
			if d != (wakeDetection{"okay_nabu", 0.99}) {
				t.Errorf("detection %+v", d)
			}
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
	t.Fatal("no detection")
}

func TestWakeHelperSupervision(t *testing.T) {
	h := fakeHelper(t)
	h.listen(chunkOf(1000))
	if len(h.audio) != 0 {
		t.Error("audio queued while no helper runs")
	}
	h.set([]string{"model"})
	waitRunning(t, h, true)
	detect(t, h)

	h.listen(chunkOf(-1))
	waitRunning(t, h, false)
	waitRunning(t, h, true)
	detect(t, h)

	h.listen(chunkOf(2))
	start := time.Now()
	for range 1000 {
		h.listen(chunkOf(0))
	}
	if time.Since(start) > 100*time.Millisecond || len(h.audio) != wakeAudioBuffer || h.dropped.Load() == 0 {
		t.Errorf("listen to a stuck helper took %s, %d chunks queued, %d dropped", time.Since(start), len(h.audio), h.dropped.Load())
	}

	h.set([]string{"model", "other"})
	waitRunning(t, h, true)
	detect(t, h)
	h.set(nil)
	waitRunning(t, h, false)
	h.listen(chunkOf(1000))
	select {
	case d := <-h.detections:
		t.Errorf("detection %+v after the helper stopped", d)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestWakeHelperMissing(t *testing.T) {
	h := newWakeHelper(filepath.Join(t.TempDir(), "wakeword"))
	go h.run()
	t.Cleanup(h.close)
	h.set([]string{"model"})
	time.Sleep(50 * time.Millisecond)
	if h.running.Load() {
		t.Error("running without a helper")
	}
}

func writeManifest(t *testing.T, dir, id, phrase string, cutoff float64, step int) {
	t.Helper()
	m := fmt.Sprintf(`{"type": "micro", "wake_word": %q, "model": "%s.tflite", "trained_languages": ["en"], "version": 2,
		"micro": {"probability_cutoff": %g, "feature_step_size": %d, "sliding_window_size": 5, "tensor_arena_size": 26080}}`, phrase, id, cutoff, step)
	os.WriteFile(filepath.Join(dir, id+".json"), []byte(m), 0o644)
	os.WriteFile(filepath.Join(dir, id+".tflite"), []byte("model"), 0o644)
}

func TestWakeModels(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, "okay_nabu", "Okay Nabu", 0.85, 10)
	writeManifest(t, dir, "hey_jarvis", "Hey Jarvis", 0.97, 10)
	writeManifest(t, dir, "slow", "Slow", 0.9, 20)
	writeManifest(t, dir, "nomodel", "No model", 0.9, 10)
	os.Remove(filepath.Join(dir, "nomodel.tflite"))
	os.WriteFile(filepath.Join(dir, "v1.json"), []byte(`{"type": "micro", "wake_word": "Old", "model": "v1.tflite", "version": 1}`), 0o644)
	models, err := loadWakeModels(dir)
	if err == nil || !strings.Contains(err.Error(), "nomodel.json") || !strings.Contains(err.Error(), "v1.json") || len(models) != 3 {
		t.Fatalf("%d models, %v", len(models), err)
	}
	if m := models[0]; m.ID != "hey_jarvis" || m.Phrase != "Hey Jarvis" || m.Path != filepath.Join(dir, "hey_jarvis.tflite") || m.Window != 5 || m.Arena != 26080 {
		t.Errorf("model %+v", m)
	}

	config := wakeConfig(models, []string{"okay_nabu", "gone"})
	want := esphome.VoiceConfig{Max: 2, Active: []string{"okay_nabu"}, Available: []esphome.WakeWord{
		{ID: "hey_jarvis", Phrase: "Hey Jarvis", Languages: []string{"en"}}, {ID: "okay_nabu", Phrase: "Okay Nabu", Languages: []string{"en"}},
		{ID: "slow", Phrase: "Slow", Languages: []string{"en"}}}}
	if !reflect.DeepEqual(config, want) {
		t.Errorf("configuration %+v", config)
	}
	if c := wakeConfig(nil, []string{"okay_nabu"}); c.Available != nil || len(c.Active) != 0 || c.Max != settings.MaxWakeWords {
		t.Errorf("configuration without models %+v", c)
	}

	for _, c := range []struct {
		active      []string
		sensitivity string
		want        string
	}{
		{[]string{"okay_nabu"}, "slightly sensitive", "okay_nabu.tflite 0.85 5 26080 10"},
		{[]string{"hey_jarvis", "okay_nabu"}, "moderately sensitive", "hey_jarvis.tflite 0.92 5 26080 10 okay_nabu.tflite 0.69 5 26080 10"},
		{[]string{"okay_nabu"}, "very sensitive", "okay_nabu.tflite 0.56 5 26080 10"},
		{[]string{"hey_jarvis"}, "very sensitive", "hey_jarvis.tflite 0.83 5 26080 10"},
		{[]string{"slow"}, "very sensitive", "slow.tflite 0.76 5 26080 20"},
		{[]string{"okay_nabu", "slow"}, "slightly sensitive", "okay_nabu.tflite 0.85 5 26080 10"},
		{[]string{"gone"}, "slightly sensitive", ""},
		{nil, "slightly sensitive", ""},
	} {
		got := strings.ReplaceAll(strings.Join(helperArgs(models, c.active, c.sensitivity), " "), dir+"/", "")
		if got != c.want {
			t.Errorf("%q %s: %q, want %q", c.active, c.sensitivity, got, c.want)
		}
	}
	if m, ok := heard(models, []string{"hey_jarvis"}, "hey_jarvis"); !ok || m.Phrase != "Hey Jarvis" {
		t.Errorf("heard %+v %t", m, ok)
	}
	if _, ok := heard(models, []string{"hey_jarvis"}, "okay_nabu"); ok {
		t.Error("a wake word that is not active was taken")
	}
}

func TestWakeBlocked(t *testing.T) {
	free := &satellite{subscribed: true}
	busy := &satellite{subscribed: true, state: satReplying}
	away := &satellite{}
	for _, c := range []struct {
		sat                             *satellite
		ringing, muted, echoFree, ready bool
		want                            string
	}{
		{free, false, false, true, true, ""},
		{free, true, false, true, true, "an alarm rings"},
		{free, false, true, true, true, "the microphones are muted"},
		{free, false, false, false, true, "the speaker sounds"},
		{busy, false, false, true, true, "a conversation runs"},
		{away, false, false, true, true, "Home Assistant is not connected"},
		{free, false, false, true, false, "the microphones are not ready"},
	} {
		if got := wakeBlocked(c.sat, c.ringing, c.muted, c.echoFree, c.ready); got != c.want {
			t.Errorf("%+v: %q, want %q", c, got, c.want)
		}
	}
}

func TestMicFeedListener(t *testing.T) {
	micSettle = 0
	t.Cleanup(func() { micSettle = 2500 * time.Millisecond })
	sounding := false
	heard := make(chan int16, 100)
	f := newMicFeed(nil, nil, &levels{}, func() bool { return sounding }, nil)
	f.listener = func(c []int16) {
		select {
		case heard <- c[0]:
		default:
		}
	}
	f.live = []int16{9}
	f.livePos.Store(1)
	f.settled.Store(true)
	mic := &fakeMic{closed: make(chan struct{})}
	mic.value.Store(5)
	f.want = true
	go f.read(mic)
	t.Cleanup(func() { f.setOpen(false) })
	if v := <-heard; v != 5 {
		t.Errorf("heard %d", v)
	}
	f.replay()
	for v := <-heard; v != 9; v = <-heard {
	}
	if v := <-heard; v != 5 {
		t.Errorf("after the replay heard %d", v)
	}
	if !f.echoFree(time.Now()) {
		t.Error("not echo free before any sound")
	}
}
