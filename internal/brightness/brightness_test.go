package brightness

import (
	"testing"

	"smart-clock-cfw/internal/display"
)

var room = Curve[7].Brightness

func settle(c *Controller, lux, offBelow float64, offset int) display.Brightness {
	var b display.Brightness
	for i := 0; i < 60; i++ {
		b = c.Update(lux, offBelow, offset)
	}
	return b
}

func TestReferencePoints(t *testing.T) {
	for _, tc := range []struct {
		name string
		lux  float64
		want display.Brightness
	}{
		{"room light, 20 raw at scale 0.1", 2.0, room},
		{"dark room, 0 raw", 0, Curve[0].Brightness},
		{"flashlight, 20900 raw", 2090, display.Brightness{Duty: 15, Current: 8}},
	} {
		var c Controller
		if got := c.Update(tc.lux, 0, 0); got != tc.want {
			t.Errorf("%s: first reading %s, want %s", tc.name, got, tc.want)
		}
		if got := settle(&c, tc.lux, 0, 0); got != tc.want {
			t.Errorf("%s: settled %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestOffset(t *testing.T) {
	var c Controller
	if got := settle(&c, 2.0, 0, 1); got != Curve[8].Brightness {
		t.Errorf("offset +1: %s", got)
	}
	if got := settle(&c, 2.0, 0, -20); got != Curve[0].Brightness {
		t.Errorf("offset -20: %s", got)
	}
}

func TestHysteresis(t *testing.T) {
	var c Controller
	for _, tc := range []struct {
		lux  float64
		step int
	}{{1.1, 5}, {1.2, 5}, {1.3, 6}, {0.9, 6}, {0.75, 5}, {0.6, 4}} {
		settle(&c, tc.lux, 0, 0)
		if c.Step() != tc.step {
			t.Errorf("%g lux: step %d, want %d", tc.lux, c.Step(), tc.step)
		}
	}
}

func TestShortSpikesAreIgnored(t *testing.T) {
	var c Controller
	settle(&c, 2.0, 0, 0)
	for _, lux := range []float64{2000, 2.0, 0, 0, 2.0, 2.0, 2000, 2000} {
		if got := c.Update(lux, 0, 0); got != room {
			t.Errorf("reading of %g lux changed the brightness to %s", lux, got)
		}
	}
	if got := c.Update(2000, 0, 0); got != Curve[9].Brightness {
		t.Errorf("third reading of 2000 lux: %s", got)
	}
}

func TestDisplayOff(t *testing.T) {
	var c Controller
	for _, tc := range []struct {
		lux, threshold float64
		off            bool
	}{{0.4, 1, true}, {1.1, 1, true}, {1.5, 1, false}, {0.4, 0, false}} {
		if got := settle(&c, tc.lux, tc.threshold, 0); (got == display.Off) != tc.off {
			t.Errorf("%g lux, threshold %g: %s", tc.lux, tc.threshold, got)
		}
	}
}

func TestLitWhileOff(t *testing.T) {
	var c Controller
	if got := settle(&c, 0, 0.5, 0); got != display.Off || c.Step() != -1 {
		t.Errorf("dark: %s, step %d", got, c.Step())
	}
	if got := c.Lit(0); got != Curve[0].Brightness {
		t.Errorf("dark, lit: %s", got)
	}
	if got := settle(&c, 0.4, 5, 0); got != display.Off || c.Lit(1) != Curve[2].Brightness {
		t.Errorf("0.4 lux, threshold 5: %s, lit with offset 1 %s", got, c.Lit(1))
	}
	settle(&c, 0, 0.5, 0)
	for i := 0; i < 2; i++ {
		if got := c.Update(2.0, 0.5, 0); got != display.Off {
			t.Errorf("reading %d of 2.0 lux after the dark: %s", i+1, got)
		}
	}
	if got := c.Update(2.0, 0.5, 0); got != Curve[7].Brightness {
		t.Errorf("third reading of 2.0 lux after the dark: %s", got)
	}
}

func TestEveryStepIsReachableAndSteady(t *testing.T) {
	var up, down []int
	var current state
	for lux := 0.0; lux < 1000; lux = lux*1.01 + 0.001 {
		current = wanted(current, lux, 0)
		if again := wanted(current, lux, 0); again != current {
			t.Fatalf("%g lux going up: step %d, then %d", lux, current.step, again.step)
		}
		if len(up) == 0 || up[len(up)-1] != current.step {
			up = append(up, current.step)
		}
	}
	for lux := 1000.0; lux > 0.0001; lux /= 1.01 {
		current = wanted(current, lux, 0)
		if again := wanted(current, lux, 0); again != current {
			t.Fatalf("%g lux going down: step %d, then %d", lux, current.step, again.step)
		}
		if len(down) == 0 || down[len(down)-1] != current.step {
			down = append(down, current.step)
		}
	}
	if len(up) != len(Curve) || len(down) != len(Curve) {
		t.Errorf("steps going up %v, going down %v", up, down)
	}
}
