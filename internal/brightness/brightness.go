// Package brightness sets the display brightness from the STK3311 light sensor.
package brightness

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"smart-clock-cfw/internal/display"
)

type Step struct {
	MinLux     float64
	Brightness display.Brightness
}

var Curve = []Step{
	{0, display.Brightness{Duty: 1, Current: 2}},
	{0.3, display.Brightness{Duty: 2, Current: 2}},
	{0.4, display.Brightness{Duty: 3, Current: 2}},
	{0.5, display.Brightness{Duty: 4, Current: 2}},
	{0.6, display.Brightness{Duty: 4, Current: 4}},
	{0.8, display.Brightness{Duty: 6, Current: 4}},
	{1.0, display.Brightness{Duty: 10, Current: 4}},
	{1.2, display.Brightness{Duty: 12, Current: 6}},
	{50, display.Brightness{Duty: 15, Current: 6}},
	{200, display.Brightness{Duty: 15, Current: 8}},
}

const (
	// A boundary has to be passed by this factor before the step changes.
	hysteresis = 1.25
	// Readings that must agree on a new step before it is applied.
	settleReadings = 3
)

// Sensor returns the sysfs directory of the stk3310 IIO device.
func Sensor() (string, error) {
	names, _ := filepath.Glob("/sys/bus/iio/devices/*/name")
	for _, p := range names {
		if name, _ := os.ReadFile(p); strings.TrimSpace(string(name)) == "stk3310" {
			return filepath.Dir(p), nil
		}
	}
	return "", fmt.Errorf("no IIO device named stk3310")
}

func ReadLux(dir string) (float64, error) {
	raw, err := readFloat(filepath.Join(dir, "in_illuminance_raw"))
	if err != nil {
		return 0, err
	}
	scale, err := readFloat(filepath.Join(dir, "in_illuminance_scale"))
	return raw * scale, err
}

func readFloat(path string) (float64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
}

type Controller struct {
	started   bool
	current   state
	candidate state
	agreed    int
}

type state struct {
	step int
	off  bool
}

// Update takes one reading per second and returns the brightness. offset
// shifts the result by whole steps of Curve; below offBelowLux the display is
// off, 0 means never.
func (c *Controller) Update(lux, offBelowLux float64, offset int) display.Brightness {
	want := wanted(c.current, lux, offBelowLux)
	if want != c.candidate {
		c.candidate, c.agreed = want, 0
	}
	c.agreed++
	if c.agreed >= settleReadings || !c.started {
		c.current, c.started = want, true
	}
	if c.current.off {
		return display.Off
	}
	return c.Lit(offset)
}

// Lit is the brightness for the light level, also while it is below the off
// threshold.
func (c *Controller) Lit(offset int) display.Brightness {
	return Curve[min(max(c.current.step+offset, 0), len(Curve)-1)].Brightness
}

// wanted is the step for lux, with hysteresis around the current state.
func wanted(current state, lux, offBelowLux float64) state {
	want := current.step
	for want+1 < len(Curve) && lux >= Curve[want+1].MinLux*hysteresis {
		want++
	}
	for want > 0 && lux < Curve[want].MinLux/hysteresis {
		want--
	}
	off := offBelowLux > 0 && lux < offBelowLux*hysteresis && (current.off || lux < offBelowLux)
	return state{want, off}
}

// Step is the current step of Curve, or -1 while the display is off.
func (c *Controller) Step() int {
	if c.current.off {
		return -1
	}
	return c.current.step
}
