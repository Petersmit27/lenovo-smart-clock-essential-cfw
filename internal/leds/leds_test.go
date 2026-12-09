package leds

import (
	"sync"
	"testing"
	"time"
)

func TestFrames(t *testing.T) {
	for _, tc := range []struct {
		name    string
		pattern Pattern
		at      time.Duration
		scale   float64
		want    [12]byte
		ended   bool
	}{
		{"off", Off, 0, 1, [12]byte{}, true},
		{"steady", Steady, 5 * time.Second, 1, [12]byte{36, 10, 102, 36, 10, 102, 36, 10, 102, 36, 10, 102}, false},
		{"steady, half scale", Steady, 0, 0.5, [12]byte{9, 3, 26, 9, 3, 26, 9, 3, 26, 9, 3, 26}, false},
		{"sweep on the first LED", Sweep, sweepPeriod / 5, 1, [12]byte{36, 10, 102}, false},
		{"sweep between the third and fourth", Sweep, sweepPeriod * 7 / 10, 1, [12]byte{6: 9, 7: 3, 8: 26, 9: 9, 10: 3, 11: 26}, false},
		{"sweep after the last LED", Sweep, sweepPeriod - time.Millisecond, 1, [12]byte{}, false},
		{"pulse at its low", Pulse, pulsePeriod, 1, [12]byte{1, 0, 4, 1, 0, 4, 1, 0, 4, 1, 0, 4}, false},
		{"pulse at its high", Pulse, pulsePeriod / 2, 1, [12]byte{36, 10, 102, 36, 10, 102, 36, 10, 102, 36, 10, 102}, false},
		{"error", Error, errorTime / 2, 1, [12]byte{0, 102, 0, 0, 102, 0, 0, 102, 0, 0, 102, 0}, false},
		{"error over", Error, errorTime, 1, [12]byte{}, true},
	} {
		got, ended := frame(tc.pattern, tc.at, tc.scale)
		if got != tc.want || ended != tc.ended {
			t.Errorf("%s: % x ended %t, want % x ended %t", tc.name, got, ended, tc.want, tc.ended)
		}
	}
}

func TestSmoothLevel(t *testing.T) {
	s := 0.0
	for range 5 {
		s = smoothLevel(s, 1)
	}
	if s < 0.98 {
		t.Errorf("after 5 frames of level 1: %.3f, want it near 1 (200 ms)", s)
	}
	for range 5 {
		s = smoothLevel(s, 0)
	}
	if s < 0.4 || s > 0.5 {
		t.Errorf("5 frames after the level fell to 0: %.3f, want it still near half", s)
	}
}

type recorder struct {
	mu     sync.Mutex
	frames [][12]byte
}

func (r *recorder) write(f [12]byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.frames = append(r.frames, f)
	return nil
}

func (r *recorder) last() ([12]byte, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.frames[len(r.frames)-1], len(r.frames)
}

func TestRedrawKeepsPattern(t *testing.T) {
	r := &recorder{}
	l := Start(r.write)
	l.Redraw()
	time.Sleep(frameTime)
	if f, n := r.last(); n != 2 || f != ([12]byte{}) {
		t.Errorf("redraw while off: %d writes, last % x, want 2 writes of zeros", n, f)
	}
	l.Show(Steady)
	time.Sleep(3 * frameTime)
	steady, before := r.last()
	l.Redraw()
	time.Sleep(3 * frameTime)
	if f, n := r.last(); n != before+1 || f != steady {
		t.Errorf("redraw while steady: %d writes, last % x, want 1 write of % x", n-before, f, steady)
	}
	l.Close()
}

func TestRun(t *testing.T) {
	r := &recorder{}
	l := Start(r.write)
	l.Show(Steady)
	l.Level(0)
	time.Sleep(10 * frameTime)
	if f, _ := r.last(); f[2] != 37 {
		t.Errorf("steady at level 0: % x, want blue at 37", f)
	}
	_, before := r.last()
	time.Sleep(3 * frameTime)
	if _, m := r.last(); m != before {
		t.Errorf("%d unchanged frames written", m-before)
	}
	l.Show(Error)
	time.Sleep(errorTime + 3*frameTime)
	f, n := r.last()
	if f != ([12]byte{}) {
		t.Errorf("after the error: % x, want off", f)
	}
	time.Sleep(3 * frameTime)
	if _, m := r.last(); m != n {
		t.Errorf("%d frames written while off", m-n)
	}
	l.Show(Pulse)
	time.Sleep(3 * frameTime)
	l.Close()
	if f, _ := r.last(); f != ([12]byte{}) {
		t.Errorf("after Close: % x, want off", f)
	}
	if r.frames[0] != ([12]byte{}) {
		t.Errorf("first frame % x, want off", r.frames[0])
	}
}
