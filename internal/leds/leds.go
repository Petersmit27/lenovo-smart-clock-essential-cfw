// Package leds shows the voice assistant's patterns on the four status LEDs.
package leds

import (
	"log"
	"math"
	"sync/atomic"
	"syscall"
	"time"
)

const Path = "/sys/devices/platform/soc/ff800000.aobus/ff805000.i2c/i2c-1/1-0054/sn3112_gva"

type Pattern int

const (
	Off Pattern = iota
	Steady
	Sweep
	Pulse
	Error
)

func (p Pattern) String() string {
	return [...]string{"off", "steady", "sweep", "pulse", "error"}[p]
}

// Colours are green, red, blue, the order of the bytes in the file.
var (
	calm = [3]float64{0.35, 0.1, 1}
	red  = [3]float64{0, 1, 0}
)

const (
	brightness  = 0.4
	frameTime   = 40 * time.Millisecond
	sweepPeriod = 1200 * time.Millisecond
	pulsePeriod = 2 * time.Second
	errorTime   = time.Second
	// quietScale is the brightness factor for level 0 while following an
	// audio level.
	quietScale = 0.25
)

// LEDs owns the status LED file: nothing else may write it while LEDs runs.
type LEDs struct {
	requests chan request
	done     chan struct{}
	write    func([12]byte) error
	// level holds the bits of the audio level to follow, NaN for none.
	level atomic.Uint64
}

type request struct {
	pattern Pattern
	redraw  bool
	quit    bool
}

// Start switches the LEDs off and starts the goroutine that draws the
// patterns with write, normally WriteFile.
func Start(write func([12]byte) error) *LEDs {
	l := &LEDs{requests: make(chan request, 8), done: make(chan struct{}), write: write}
	l.level.Store(math.Float64bits(math.NaN()))
	go l.run()
	return l
}

// Show replaces the pattern and stops following an audio level.
func (l *LEDs) Show(p Pattern) {
	l.level.Store(math.Float64bits(math.NaN()))
	l.requests <- request{pattern: p}
}

// Level makes the brightness of the pattern follow an audio level from 0 to
// 1, smoothed, until the next Show. It does not block.
func (l *LEDs) Level(v float64) {
	l.level.Store(math.Float64bits(min(max(v, 0), 1)))
}

// Redraw writes the current pattern's frame again, also when it has not
// changed, to replace what another program wrote to the LEDs.
func (l *LEDs) Redraw() { l.requests <- request{redraw: true} }

// Close switches the LEDs off and stops the goroutine.
func (l *LEDs) Close() {
	l.requests <- request{quit: true}
	<-l.done
}

func (l *LEDs) run() {
	defer close(l.done)
	failing, stale := false, false
	var last [12]byte
	draw := func(f [12]byte) {
		err := l.write(f)
		if err == nil {
			last, stale = f, false
		}
		if err != nil && !failing {
			log.Printf("status LEDs: %v", err)
		} else if err == nil && failing {
			log.Printf("status LEDs work again")
		}
		failing = err != nil
	}
	draw([12]byte{})
	if !failing {
		log.Printf("status LEDs off")
	}
	pattern := Off
	var started time.Time
	var smooth float64
	ticker := time.NewTicker(frameTime)
	ticker.Stop()
	defer ticker.Stop()
	for {
		select {
		case r := <-l.requests:
			if r.quit {
				draw([12]byte{})
				return
			}
			if r.redraw {
				stale = true
				if pattern != Off {
					continue
				}
			} else {
				pattern, started, smooth = r.pattern, time.Now(), 0
			}
			if pattern == Off {
				ticker.Stop()
				draw([12]byte{})
				continue
			}
			ticker.Reset(frameTime)
		case <-ticker.C:
		}
		scale := 1.0
		if v := math.Float64frombits(l.level.Load()); !math.IsNaN(v) {
			smooth = smoothLevel(smooth, v)
			scale = quietScale + (1-quietScale)*smooth
		}
		f, ended := frame(pattern, time.Since(started), scale)
		if ended {
			pattern = Off
			ticker.Stop()
		}
		if f != last || failing || stale {
			draw(f)
		}
	}
}

// smoothLevel follows a rising level fast and a falling one slowly, so the
// LEDs do not flicker with every syllable.
func smoothLevel(smooth, level float64) float64 {
	k := 0.15
	if level > smooth {
		k = 0.6
	}
	return smooth + (level-smooth)*k
}

// frame is the LED bytes of pattern p at time t after it started, with its
// brightness multiplied by scale. ended reports that the pattern is over and
// the frame is all off.
func frame(p Pattern, t time.Duration, scale float64) (f [12]byte, ended bool) {
	colour := calm
	var env [4]float64
	switch p {
	case Steady:
		env = [4]float64{1, 1, 1, 1}
	case Sweep:
		pos := 5*phase(t, sweepPeriod) - 1
		for i := range env {
			env[i] = max(0, 1-math.Abs(pos-float64(i)))
		}
	case Pulse:
		v := 0.2 + 0.8*(1-math.Cos(2*math.Pi*phase(t, pulsePeriod)))/2
		env = [4]float64{v, v, v, v}
	case Error:
		if t >= errorTime {
			return f, true
		}
		colour = red
		env = [4]float64{1, 1, 1, 1}
	default:
		return f, true
	}
	for i, e := range env {
		v := e * scale
		for c := range 3 {
			f[3*i+c] = byte(math.Round(255 * brightness * colour[c] * v * v))
		}
	}
	return f, false
}

func phase(t, period time.Duration) float64 {
	return float64(t%period) / float64(period)
}

// WriteFile writes all 12 bytes in one write(): the driver reports 0 bytes
// written, and reading the file would turn the LEDs on white.
func WriteFile(f [12]byte) error {
	fd, err := syscall.Open(Path, syscall.O_WRONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	_, err = syscall.Write(fd, f[:])
	return err
}
