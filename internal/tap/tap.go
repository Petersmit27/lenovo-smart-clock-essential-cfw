// Package tap detects taps on the clock from the mir3da accelerometer.
package tap

import (
	"encoding/binary"
	"math"
	"os"
	"time"
)

// Thresholds in accelerometer counts (1 g is ~512) and in reports, which
// arrive ~120 times per second.
const (
	spikeAbove      = 80
	quietBelow      = 25
	maxSpikeReports = 36
	quietAfter      = 30
	baselineReports = 32
)

// Detector looks for a short, strong spike in the length of the acceleration
// vector. A spike ends after quietAfter reports below quietBelow, so spikes
// that follow each other without a quiet gap, as when the clock is moved,
// count as one long spike.
type Detector struct {
	reports    int
	baseline   float64
	inSpike    bool
	spikeStart int
	lastLoud   int
	peak       float64
}

// Update takes one report and returns true when it completes a tap.
func (d *Detector) Update(x, y, z int) bool {
	length := math.Sqrt(float64(x*x + y*y + z*z))
	if d.reports == 0 {
		d.baseline = length
	}
	d.reports++
	deviation := math.Abs(length - d.baseline)
	d.baseline += (length - d.baseline) / baselineReports
	loud := deviation >= quietBelow
	if !d.inSpike {
		if loud {
			d.inSpike, d.spikeStart, d.lastLoud, d.peak = true, d.reports, d.reports, deviation
		}
		return false
	}
	d.peak = max(d.peak, deviation)
	if loud {
		d.lastLoud = d.reports
	}
	if d.reports-d.lastLoud < quietAfter {
		return false
	}
	d.inSpike = false
	return d.peak > spikeAbove && d.lastLoud-d.spikeStart < maxSpikeReports
}

const eventSize = 16

// Read sends the time of each tap until the file is closed. A report is the
// ABS_X, ABS_Y and ABS_Z values that changed, ended by EV_SYN.
func Read(f *os.File, taps chan<- time.Time) error {
	var d Detector
	var axes [3]int
	buf := make([]byte, eventSize*64)
	for {
		n, err := f.Read(buf)
		if err != nil {
			return err
		}
		for off := 0; off+eventSize <= n; off += eventSize {
			typ := binary.LittleEndian.Uint16(buf[off+8:])
			code := binary.LittleEndian.Uint16(buf[off+10:])
			value := int32(binary.LittleEndian.Uint32(buf[off+12:]))
			switch {
			case typ == 3 && code < 3:
				axes[code] = int(value)
			case typ == 0 && d.Update(axes[0], axes[1], axes[2]):
				select {
				case taps <- time.Now():
				default:
				}
			}
		}
	}
}
