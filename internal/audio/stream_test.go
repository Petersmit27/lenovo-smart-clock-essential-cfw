package audio

import (
	"encoding/binary"
	"maps"
	"math"
	"math/rand/v2"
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
	done := p.PlayStream(Media, samples)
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

func TestAnnouncementOverMedia(t *testing.T) {
	d := &levelDevice{}
	p := start(func(bool) error { return nil }, d.open, testLateJob)
	p.SetStreamGain(1)
	media := make(chan []float32, 1)
	p.PlayStream(Media, media)
	media <- constant(0.5, 20*periodFrames)
	close(media)
	d.waitFor(t, "0s", "50ns")

	spoken := make(chan []float32, 1)
	spoken <- constant(0.2, 3*periodFrames)
	close(spoken)
	done := p.PlayStream(Announcement, spoken)
	d.waitFor(t, "0s", "50ns", "20ns", "0s", "50ns", "0s", "drain", "close")
	if !closed(done) {
		t.Error("done is open after the announcement")
	}
	p.Close()
}

func TestHeldMediaWaitsUnread(t *testing.T) {
	d := &levelDevice{}
	p := start(func(bool) error { return nil }, d.open, testLateJob)
	p.SetStreamGain(1)
	media := make(chan []float32, 1)
	done := p.PlayStream(Media, media)
	media <- constant(0.5, 2*periodFrames)
	d.waitFor(t, "0s", "50ns", "0s")
	p.HoldMedia(true)
	d.waitFor(t, "0s", "50ns", "0s", "close")
	media <- constant(0.25, 2*periodFrames)
	time.Sleep(50 * time.Millisecond)
	if len(media) != 1 {
		t.Fatal("held media was read")
	}
	p.HoldMedia(false)
	close(media)
	d.waitFor(t, "0s", "50ns", "0s", "close", "0s", "25ns", "0s", "drain", "close")
	if !closed(done) {
		t.Error("done is open after the media")
	}
	p.Close()
}

func TestStreamWithoutSamplesLeavesAmplifierOff(t *testing.T) {
	f := &fakeAudio{}
	p := start(f.amplifier, f.open, testLateJob)
	samples := make(chan []float32)
	done := p.PlayStream(Media, samples)
	time.Sleep(testLateJob + 50*time.Millisecond)
	if calls, _ := f.snapshot(); !slices.Equal(calls, []string{"off", "off"}) {
		t.Errorf("calls %v while no samples came", calls)
	}
	p.StopStream(Media)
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
	done := p.PlayStream(Media, samples)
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
	p.StopStream(Media)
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
		done := p.PlayStream(Media, samples)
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
	done := p.PlayStream(Media, samples)
	samples <- make([]float32, 100*periodFrames)
	time.Sleep(20 * time.Millisecond)
	p.Close()
	if !closed(done) {
		t.Error("done is open after Close")
	}
	d.idleAndLow(t, testLateJob, "after Close")
}

type alarmDevice struct {
	driverDevice
	c *alarmCheck
}

type alarmCheck struct {
	mu    sync.Mutex
	d     *fakeDriver
	first time.Time
	other int
}

func (c *alarmCheck) started() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.first
}

func (c *alarmCheck) open() (device, error) {
	dev, err := c.d.openDevice()
	if err != nil {
		return nil, err
	}
	return alarmDevice{dev.(driverDevice), c}, nil
}

func (v alarmDevice) write(frames []byte) error {
	err := v.driverDevice.write(frames)
	level := float64(int32(binary.LittleEndian.Uint32(frames))) / math.MaxInt32
	v.c.mu.Lock()
	defer v.c.mu.Unlock()
	switch {
	case math.Abs(level-0.8) < 1e-3 && v.c.first.IsZero():
		v.c.first = time.Now()
	case math.Abs(level-0.8) >= 1e-3 && !v.c.first.IsZero():
		v.c.other++
	}
	return err
}

func TestAlarmSoundsWhateverTheStream(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	streams := map[string]func(p *Player){
		"none":    func(*Player) {},
		"waiting": func(p *Player) { p.PlayStream(Media, make(chan []float32)) },
		"dry": func(p *Player) {
			s := make(chan []float32, 1)
			s <- constant(0.1, periodFrames)
			p.PlayStream(Media, s)
		},
		"playing": func(p *Player) {
			s := make(chan []float32, 1)
			s <- constant(0.1, 500*periodFrames)
			p.PlayStream(Media, s)
		},
		"ending": func(p *Player) {
			s := make(chan []float32, 1)
			s <- constant(0.1, (1+rng.IntN(8))*periodFrames)
			close(s)
			p.PlayStream(Media, s)
		},
		"closed": func(p *Player) {
			s := make(chan []float32)
			close(s)
			p.PlayStream(Media, s)
		},
		"held": func(p *Player) {
			s := make(chan []float32, 1)
			s <- constant(0.1, 500*periodFrames)
			p.PlayStream(Media, s)
			p.HoldMedia(true)
		},
		"announcing": func(p *Player) {
			s := make(chan []float32, 1)
			s <- constant(0.1, 500*periodFrames)
			p.PlayStream(Media, s)
			a := make(chan []float32, 1)
			a <- constant(0.2, (1+rng.IntN(8))*periodFrames)
			close(a)
			p.PlayStream(Announcement, a)
		},
		"stopped": func(p *Player) {
			p.PlayStream(Media, make(chan []float32, 1))
			p.StopStream(Media)
		},
	}
	names := slices.Sorted(maps.Keys(streams))
	for run := range 30 {
		name := names[rng.IntN(len(names))]
		c := &alarmCheck{d: &fakeDriver{jobDelay: testJobDelay}}
		p := start(c.d.amplifier, c.open, testLateJob)
		p.SetStreamGain(1)
		streams[name](p)
		time.Sleep(time.Duration(rng.IntN(30)) * time.Millisecond)
		asked := time.Now()
		p.Play(Sound{Clip: constant(0.8, periodFrames), Gain: 1, Loop: true})
		if rng.IntN(2) == 0 {
			streams[names[rng.IntN(len(names))]](p)
		}
		for start := time.Now(); time.Since(start) < time.Second && c.started().IsZero(); {
			time.Sleep(time.Millisecond)
		}
		time.Sleep(60 * time.Millisecond)
		c.mu.Lock()
		first, other := c.first, c.other
		c.mu.Unlock()
		c.d.mu.Lock()
		silent := c.d.silent
		c.d.mu.Unlock()
		if first.IsZero() || first.Sub(asked) > 250*time.Millisecond || other > 0 || len(silent) > 0 {
			t.Fatalf("run %d, %s: alarm after %s, %d other periods after it, %v", run, name, first.Sub(asked), other, silent)
		}
		p.Close()
	}
}
