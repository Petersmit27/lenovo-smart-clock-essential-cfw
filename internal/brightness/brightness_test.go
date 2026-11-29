package brightness

import (
	"testing"

	"smart-clock-cfw/internal/display"
)

var stock = display.Brightness{Duty: 10, Current: 4}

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
		{"room light, 217 raw at scale 0.1", 21.7, stock},
		{"sensor covered, 4 raw", 0.4, Curve[0].Brightness},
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
	if got := settle(&c, 21.7, 0, 1); got != Curve[7].Brightness {
		t.Errorf("offset +1: %s", got)
	}
	if got := settle(&c, 21.7, 0, -20); got != Curve[0].Brightness {
		t.Errorf("offset -20: %s", got)
	}
}

func TestHysteresis(t *testing.T) {
	var c Controller
	for _, tc := range []struct {
		lux  float64
		step int
	}{{14, 5}, {16, 5}, {19, 6}, {13, 6}, {11, 5}} {
		settle(&c, tc.lux, 0, 0)
		if c.Step() != tc.step {
			t.Errorf("%g lux: step %d, want %d", tc.lux, c.Step(), tc.step)
		}
	}
}

func TestShortSpikesAreIgnored(t *testing.T) {
	var c Controller
	settle(&c, 21.7, 0, 0)
	for _, lux := range []float64{2000, 21.7, 0, 0, 21.7, 21.7, 2000, 2000} {
		if got := c.Update(lux, 0, 0); got != stock {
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
