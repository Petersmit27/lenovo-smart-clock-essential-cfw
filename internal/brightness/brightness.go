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
	{0.5, display.Brightness{Duty: 2, Current: 2}},
	{1, display.Brightness{Duty: 3, Current: 2}},
	{2, display.Brightness{Duty: 4, Current: 2}},
	{4, display.Brightness{Duty: 4, Current: 4}},
	{8, display.Brightness{Duty: 6, Current: 4}},
	{15, display.Brightness{Duty: 10, Current: 4}},
	{50, display.Brightness{Duty: 12, Current: 6}},
	{150, display.Brightness{Duty: 15, Current: 6}},
	{500, display.Brightness{Duty: 15, Current: 8}},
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
	step      int
	candidate int
	agreed    int
}

// Update takes one reading per second and returns the brightness. offset
// shifts the result by whole steps of Curve; below offBelowLux the display is
// off, 0 means never.
func (c *Controller) Update(lux, offBelowLux float64, offset int) display.Brightness {
	want := wantedStep(c.step, lux, offBelowLux)
	if want != c.candidate {
		c.candidate, c.agreed = want, 0
	}
	c.agreed++
	if c.agreed >= settleReadings || !c.started {
		c.step, c.started = want, true
	}
	if c.step < 0 {
		return display.Off
	}
	return Curve[min(max(c.step+offset, 0), len(Curve)-1)].Brightness
}

// wantedStep is the step for lux, or -1 for off, with hysteresis around the
// current step.
func wantedStep(current int, lux, offBelowLux float64) int {
	want := max(current, 0)
	for want+1 < len(Curve) && lux >= Curve[want+1].MinLux*hysteresis {
		want++
	}
	for want > 0 && lux < Curve[want].MinLux/hysteresis {
		want--
	}
	if offBelowLux > 0 && lux < offBelowLux*hysteresis && (current < 0 || lux < offBelowLux) {
		return -1
	}
	return want
}

// Step is the current step of Curve, or -1 while the display is off.
func (c *Controller) Step() int {
	return c.step
}
