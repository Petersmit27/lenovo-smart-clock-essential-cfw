package audio

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"testing"
	"time"
)

type fakeDriver struct {
	mu        sync.Mutex
	jobDelay  time.Duration
	gpio      bool
	inited    bool
	jobAt     time.Time
	open      bool
	failOnAt  int
	ons       int
	failOpen  int
	failWrite int
	writes    int
	silent    []string
}

func (d *fakeDriver) runJob() {
	if !d.jobAt.IsZero() && !time.Now().Before(d.jobAt) {
		d.gpio = true
		d.jobAt = time.Time{}
	}
}

func (d *fakeDriver) amplifier(on bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.runJob()
	if on {
		d.ons++
		if d.ons == d.failOnAt {
			return errors.New("control failed")
		}
	}
	switch {
	case !on:
		d.gpio = false
	case !d.inited:
		if d.jobAt.IsZero() {
			d.jobAt = time.Now().Add(d.jobDelay)
		}
		d.inited = true
	default:
		d.gpio = true
	}
	return nil
}

func (d *fakeDriver) openDevice() (device, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.open {
		return nil, errors.New("opened twice")
	}
	if d.failOpen > 0 {
		d.failOpen--
		return nil, errors.New("busy")
	}
	d.open = true
	return driverDevice{d}, nil
}

type driverDevice struct{ d *fakeDriver }

func (v driverDevice) write([]byte) error {
	d := v.d
	d.mu.Lock()
	d.runJob()
	d.writes++
	if !d.gpio {
		d.silent = append(d.silent, fmt.Sprintf("write %d with gpio-453 low", d.writes))
	}
	fail := d.failWrite > 0
	if fail {
		d.failWrite--
	}
	d.mu.Unlock()
	time.Sleep(600 * time.Microsecond)
	if fail {
		return errors.New("write failed")
	}
	return nil
}

func (v driverDevice) drain() error { return nil }

func (v driverDevice) close() {
	v.d.mu.Lock()
	defer v.d.mu.Unlock()
	v.d.open = false
	v.d.inited = false
}

func (d *fakeDriver) idleAndLow(t *testing.T, lateJob time.Duration, when string) {
	t.Helper()
	time.Sleep(lateJob + 30*time.Millisecond)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.runJob()
	if d.gpio || d.open {
		t.Fatalf("%s: gpio-453 high %t, device open %t, want both off", when, d.gpio, d.open)
	}
	if len(d.silent) > 0 {
		t.Fatalf("%s: %v", when, d.silent)
	}
}

const (
	testLateJob  = 100 * time.Millisecond
	testJobDelay = 77 * time.Millisecond
)

func soundOf(periods int, loop bool) Sound {
	return Sound{Clip: make([]float32, periods*periodFrames), Gain: 1, Loop: loop}
}

func TestAmplifierHighWheneverWritten(t *testing.T) {
	steps := []struct {
		name string
		do   func(p *Player)
	}{
		{"short", func(p *Player) { p.Play(soundOf(1, false)) }},
		{"longer than the late job", func(p *Player) { p.Play(soundOf(250, false)) }},
		{"loop", func(p *Player) { p.Play(soundOf(3, true)) }},
		{"stop", func(p *Player) { p.Stop() }},
		{"stream", func(p *Player) {
			samples := make(chan []float32, 1)
			samples <- make([]float32, 40*periodFrames)
			close(samples)
			p.PlayStream(Media, samples)
		}},
		{"stop stream", func(p *Player) { p.StopStream(Media) }},
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for run := range 5 {
		d := &fakeDriver{jobDelay: testJobDelay}
		p := start(d.amplifier, d.openDevice, testLateJob)
		var seq []string
		for range 12 {
			s := steps[rng.IntN(len(steps))]
			seq = append(seq, s.name)
			s.do(p)
			time.Sleep(time.Duration(rng.IntN(150)) * time.Millisecond)
		}
		p.Stop()
		p.StopStream(Media)
		d.idleAndLow(t, testLateJob, fmt.Sprintf("run %d %v", run, seq))
		p.Close()
	}
}

func TestLateOffRacesNewSound(t *testing.T) {
	for _, gap := range []time.Duration{-2, -1, 0, 1, 2} {
		d := &fakeDriver{jobDelay: testJobDelay}
		p := start(d.amplifier, d.openDevice, testLateJob)
		d.idleAndLow(t, testLateJob, "start")
		p.Play(soundOf(1, false))
		time.Sleep(testLateJob + gap*time.Millisecond)
		p.Play(soundOf(300, false))
		time.Sleep(testLateJob)
		d.mu.Lock()
		on, silent := d.gpio, d.silent
		d.mu.Unlock()
		if !on || len(silent) > 0 {
			t.Fatalf("gap %d ms: gpio-453 high %t during the second sound, %v", gap, on, silent)
		}
		p.Stop()
		d.idleAndLow(t, testLateJob, fmt.Sprintf("gap %d ms", gap))
		p.Close()
	}
}

func TestFailuresLeaveAmplifierOff(t *testing.T) {
	for _, tc := range []struct {
		name string
		d    *fakeDriver
	}{
		{"first on fails", &fakeDriver{jobDelay: testJobDelay, failOnAt: 1}},
		{"second on fails", &fakeDriver{jobDelay: testJobDelay, failOnAt: 2}},
		{"open fails", &fakeDriver{jobDelay: testJobDelay, failOpen: 1}},
		{"write fails", &fakeDriver{jobDelay: testJobDelay, failWrite: 1}},
	} {
		d := tc.d
		p := start(d.amplifier, d.openDevice, testLateJob)
		p.Play(soundOf(3, false))
		d.idleAndLow(t, testLateJob, tc.name)
		p.Play(soundOf(1, false))
		d.idleAndLow(t, testLateJob, tc.name+", next sound")
		p.Close()
	}
}

func TestLoopedSoundSurvivesFailures(t *testing.T) {
	old := retryEvery
	retryEvery = 10 * time.Millisecond
	t.Cleanup(func() { retryEvery = old })
	for _, tc := range []struct {
		name string
		d    *fakeDriver
	}{
		{"first on fails", &fakeDriver{jobDelay: testJobDelay, failOnAt: 1}},
		{"second on fails", &fakeDriver{jobDelay: testJobDelay, failOnAt: 2}},
		{"open fails", &fakeDriver{jobDelay: testJobDelay, failOpen: 1}},
		{"write fails", &fakeDriver{jobDelay: testJobDelay, failWrite: 1}},
	} {
		d := tc.d
		p := start(d.amplifier, d.openDevice, testLateJob)
		p.Play(soundOf(3, true))
		time.Sleep(200 * time.Millisecond)
		d.mu.Lock()
		sounding := d.gpio && d.open
		d.mu.Unlock()
		if !sounding {
			t.Errorf("%s: the looped sound did not come back", tc.name)
		}
		p.Stop()
		d.idleAndLow(t, testLateJob, tc.name+", stopped")
		p.Close()
	}
}

func TestCloseWhilePlayingLeavesAmplifierOff(t *testing.T) {
	d := &fakeDriver{jobDelay: testJobDelay}
	p := start(d.amplifier, d.openDevice, testLateJob)
	p.Play(soundOf(3, true))
	time.Sleep(10 * time.Millisecond)
	p.Close()
	d.idleAndLow(t, testLateJob, "after Close")
}

func TestSwitchOffLeftOnByAnotherProgram(t *testing.T) {
	d := &fakeDriver{jobDelay: testJobDelay}
	p := start(d.amplifier, d.openDevice, testLateJob)
	d.idleAndLow(t, testLateJob, "start")
	d.amplifier(true)
	d.amplifier(true)
	p.SwitchOff()
	d.idleAndLow(t, testLateJob, "switched on by another program")

	p.Play(soundOf(3, true))
	time.Sleep(20 * time.Millisecond)
	p.SwitchOff()
	time.Sleep(testLateJob)
	d.mu.Lock()
	on, silent := d.gpio, d.silent
	d.mu.Unlock()
	if !on || len(silent) > 0 {
		t.Fatalf("SwitchOff during a sound: gpio-453 high %t, %v", on, silent)
	}
	p.Stop()
	d.idleAndLow(t, testLateJob, "after the sound")
	p.Close()
}
