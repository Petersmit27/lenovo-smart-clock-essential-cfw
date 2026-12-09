package audio

import (
	"slices"
	"sync"
	"testing"
	"time"
)

type fakeAudio struct {
	mu     sync.Mutex
	calls  []string
	writes int
}

func (f *fakeAudio) log(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if call == "write" {
		f.writes++
		if len(f.calls) > 0 && f.calls[len(f.calls)-1] == "write" {
			return
		}
	}
	f.calls = append(f.calls, call)
}

func (f *fakeAudio) snapshot() ([]string, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls), f.writes
}

func (f *fakeAudio) amplifier(on bool) error {
	f.log(map[bool]string{true: "on", false: "off"}[on])
	return nil
}

func (f *fakeAudio) open() (device, error) {
	f.log("open")
	return fakeDevice{f}, nil
}

type fakeDevice struct{ f *fakeAudio }

func (d fakeDevice) write([]byte) error { d.f.log("write"); return nil }
func (d fakeDevice) drain() error       { d.f.log("drain"); return nil }
func (d fakeDevice) close()             { d.f.log("close") }

func waitFor(t *testing.T, f *fakeAudio, want []string) {
	t.Helper()
	var got []string
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if got, _ = f.snapshot(); slices.Equal(got, want) {
			return
		}
	}
	t.Fatalf("calls %v, want %v", got, want)
}

func TestShortSoundSwitchesOffTwice(t *testing.T) {
	f := &fakeAudio{}
	p := start(f.amplifier, f.open, 200*time.Millisecond)
	waitFor(t, f, []string{"off", "off"})

	p.Play(Sound{Clip: make([]float32, periodFrames/2), Gain: 1})
	waitFor(t, f, []string{"off", "off", "on", "on", "open", "write", "drain", "close", "off", "off"})
	if _, writes := f.snapshot(); writes != leadPeriods+1 {
		t.Errorf("%d periods written, want %d: %d of silence and 1 of sound", writes, leadPeriods+1, leadPeriods)
	}
	p.Close()
}

func TestNewSoundCancelsLateOff(t *testing.T) {
	f := &fakeAudio{}
	p := start(f.amplifier, f.open, 300*time.Millisecond)
	p.Play(Sound{Clip: make([]float32, periodFrames), Gain: 1})
	waitFor(t, f, []string{"off", "on", "on", "open", "write", "drain", "close", "off"})
	p.Play(Sound{Clip: make([]float32, Rate), Gain: 1, Loop: true})
	time.Sleep(500 * time.Millisecond)
	calls, _ := f.snapshot()
	if want := []string{"off", "on", "on", "open", "write", "drain", "close", "off", "on", "on", "open", "write"}; !slices.Equal(calls, want) {
		t.Fatalf("calls %v, want %v", calls, want)
	}
	p.Stop()
	waitFor(t, f, append(calls, "close", "off"))
	p.Close()
}

func TestCloseWaitsForLateJob(t *testing.T) {
	f := &fakeAudio{}
	p := start(f.amplifier, f.open, 300*time.Millisecond)
	p.Play(Sound{Clip: make([]float32, Rate), Gain: 1, Loop: true})
	waitFor(t, f, []string{"off", "on", "on", "open", "write"})
	p.Close()
	calls, _ := f.snapshot()
	if want := []string{"off", "on", "on", "open", "write", "close", "off", "off"}; !slices.Equal(calls, want) {
		t.Errorf("calls %v, want %v", calls, want)
	}
}
