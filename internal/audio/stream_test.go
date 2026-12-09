package audio

import (
	"encoding/binary"
	"math"
	"slices"
	"sync"
	"testing"
	"time"
)

// levelDevice keeps the first sample of each period written, rounded to
// hundredths, and "drain" and "close".
type levelDevice struct {
	mu     sync.Mutex
	events []string
}

func (d *levelDevice) open() (device, error) { return d, nil }

func (d *levelDevice) write(frames []byte) error {
	v := float64(int32(binary.LittleEndian.Uint32(frames))) / math.MaxInt32
	d.add(time.Duration(math.Round(v * 100)).String())
	time.Sleep(time.Millisecond)
	return nil
}

func (d *levelDevice) drain() error { d.add("drain"); return nil }
func (d *levelDevice) close()       { d.add("close") }

// add keeps one entry for a run of equal ones.
func (d *levelDevice) add(e string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.events) == 0 || d.events[len(d.events)-1] != e {
		d.events = append(d.events, e)
	}
}

func (d *levelDevice) waitFor(t *testing.T, want ...string) {
	t.Helper()
	var got []string
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		d.mu.Lock()
		got = slices.Clone(d.events)
		d.mu.Unlock()
		if slices.Equal(got, want) {
			return
		}
	}
	t.Fatalf("got %v, want %v", got, want)
}

func constant(v float32, frames int) []float32 {
	s := make([]float32, frames)
	for i := range s {
		s[i] = v
	}
	return s
}

func closed(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	case <-time.After(time.Second):
		return false
	}
}

// Levels are hundredths of full scale as durations: 25ns is 0.25.
func TestStreamGivesWayToSounds(t *testing.T) {
	d := &levelDevice{}
	p := start(func(bool) error { return nil }, d.open, testLateJob)
	p.SetStreamGain(0.5)
	samples := make(chan []float32)
	done := p.PlayStream(samples)
	samples <- constant(0.5, 200*periodFrames)
	d.waitFor(t, "0s", "25ns")

	p.Play(Sound{Clip: constant(0.8, 3*periodFrames), Gain: 1})
	d.waitFor(t, "0s", "25ns", "80ns", "0s", "25ns", "0s")

	p.SetStreamGain(0.25)
	samples <- constant(0.6, 2*periodFrames)
	close(samples)
	d.waitFor(t, "0s", "25ns", "80ns", "0s", "25ns", "0s", "15ns", "0s", "drain", "close")
	if !closed(done) {
		t.Error("done is open after the end of the stream")
	}
	p.Close()
}

func TestStreamWithoutSamplesLeavesAmplifierOff(t *testing.T) {
	f := &fakeAudio{}
	p := start(f.amplifier, f.open, testLateJob)
	samples := make(chan []float32)
	done := p.PlayStream(samples)
	time.Sleep(testLateJob + 50*time.Millisecond)
	if calls, _ := f.snapshot(); !slices.Equal(calls, []string{"off", "off"}) {
		t.Errorf("calls %v while no samples came", calls)
	}
	p.StopStream()
	if !closed(done) {
		t.Error("done is open after StopStream")
	}
	p.Close()
}

func TestAlarmDuringStalledStream(t *testing.T) {
	d := &fakeDriver{jobDelay: testJobDelay}
	p := start(d.amplifier, d.openDevice, testLateJob)
	p.SetStreamGain(1)
	samples := make(chan []float32, 1)
	done := p.PlayStream(samples)
	samples <- make([]float32, periodFrames)
	time.Sleep(50 * time.Millisecond)
	p.Play(soundOf(3, true))
	time.Sleep(testLateJob)
	d.mu.Lock()
	on, open, silent := d.gpio, d.open, d.silent
	d.mu.Unlock()
	if !on || !open || len(silent) > 0 {
		t.Fatalf("alarm over a stalled stream: gpio-453 high %t, open %t, %v", on, open, silent)
	}
	p.Stop()
	p.StopStream()
	d.idleAndLow(t, testLateJob, "after the alarm and the stream")
	if !closed(done) {
		t.Error("done is open after StopStream")
	}
	p.Close()
}

func TestStreamDroppedWhenSpeakerFails(t *testing.T) {
	for _, tc := range []struct {
		name string
		d    *fakeDriver
	}{
		{"open fails", &fakeDriver{jobDelay: testJobDelay, failOpen: 1}},
		{"write fails", &fakeDriver{jobDelay: testJobDelay, failWrite: 1}},
	} {
		d := tc.d
		p := start(d.amplifier, d.openDevice, testLateJob)
		samples := make(chan []float32, 1)
		done := p.PlayStream(samples)
		samples <- make([]float32, 10*periodFrames)
		if !closed(done) {
			t.Errorf("%s: done is open", tc.name)
		}
		d.idleAndLow(t, testLateJob, tc.name)
		p.Play(soundOf(1, false))
		d.idleAndLow(t, testLateJob, tc.name+", next sound")
		p.Close()
	}
}

func TestCloseEndsStream(t *testing.T) {
	d := &fakeDriver{jobDelay: testJobDelay}
	p := start(d.amplifier, d.openDevice, testLateJob)
	samples := make(chan []float32, 1)
	done := p.PlayStream(samples)
	samples <- make([]float32, 100*periodFrames)
	time.Sleep(20 * time.Millisecond)
	p.Close()
	if !closed(done) {
		t.Error("done is open after Close")
	}
	d.idleAndLow(t, testLateJob, "after Close")
}
