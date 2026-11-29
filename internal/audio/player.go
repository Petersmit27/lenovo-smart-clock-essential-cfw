// Package audio plays sounds on the speaker through the ALSA kernel interface.
package audio

import (
	"log"
	"math"
	"time"
)

const (
	Rate         = 48000
	periodFrames = 1024
	periods      = 4
	// gpio-453 follows "Dummy Power" on only 2 to 3 s later, see
	// docs/hardware.md. Sounds wait this long after switching on.
	amplifierDelay = 3 * time.Second
	// The amplifier stays on this long after the last sound, so that a
	// following sound does not wait for it again.
	idleHold = 30 * time.Second
)

// Sound is a mono clip at Rate, samples from -1 to 1, played on both channels.
type Sound struct {
	Clip []float32
	// Gain multiplies the samples; 1 plays them at full scale.
	Gain float64
	Loop bool
	// RampUp raises the gain from 30 dB below Gain to Gain over this time.
	RampUp time.Duration
}

// Player plays one sound at a time.
type Player struct {
	requests chan request
	done     chan struct{}
}

type request struct {
	sound *Sound
	quit  bool
}

type playing struct {
	Sound
	pos    int
	frames int
}

// Start starts the player. It first switches the amplifier off, in case an
// earlier process left it on.
func Start() *Player {
	p := &Player{requests: make(chan request, 8), done: make(chan struct{})}
	go p.run()
	return p
}

// Play replaces the sound that is playing, if any.
func (p *Player) Play(s Sound) { p.requests <- request{sound: &s} }

func (p *Player) Stop() { p.requests <- request{} }

// Close stops the sound and switches the amplifier off.
func (p *Player) Close() {
	p.requests <- request{quit: true}
	<-p.done
}

func Decibels(db float64) float64 { return math.Pow(10, db/20) }

func (p *Player) run() {
	defer close(p.done)
	switchOff(time.Now())
	var current *playing
	var dev *pcm
	var poweredAt, lastSound time.Time
	buf := make([]byte, periodFrames*frameBytes)
	mix := make([]float64, periodFrames)
	closeDevice := func() {
		if dev != nil {
			dev.close()
			dev = nil
			switchOff(poweredAt)
			log.Printf("audio: amplifier off")
		}
	}
	apply := func(r request) bool {
		current = nil
		if r.sound != nil {
			current = &playing{Sound: *r.sound}
		}
		return !r.quit
	}
	for {
		running := true
		if current == nil {
			var idle <-chan time.Time
			if dev != nil {
				idle = time.After(time.Until(lastSound.Add(idleHold)))
			}
			select {
			case r := <-p.requests:
				running = apply(r)
			case <-idle:
				closeDevice()
				continue
			}
		}
		for pending := true; pending && running; {
			select {
			case r := <-p.requests:
				running = apply(r)
			default:
				pending = false
			}
		}
		if !running {
			closeDevice()
			return
		}
		if current == nil {
			continue
		}
		if dev == nil {
			var err error
			if dev, err = open(); err != nil {
				log.Printf("audio: %v", err)
				current = nil
				continue
			}
			poweredAt = time.Now()
			log.Printf("audio: amplifier on, %d frames per period, %d in the buffer", dev.periodFrames, dev.bufferFrames)
		}
		clear(mix)
		if time.Since(poweredAt) >= amplifierDelay && current.render(mix) {
			current = nil
		}
		encode(buf, mix)
		if err := dev.write(buf); err != nil {
			log.Printf("audio: write: %v", err)
			closeDevice()
			current = nil
			continue
		}
		lastSound = time.Now()
		if current == nil {
			dev.drain()
		}
	}
}

func open() (*pcm, error) {
	if err := setAmplifier(true); err != nil {
		return nil, err
	}
	dev, err := openPCM(Rate, periodFrames, periods)
	if err != nil {
		switchOff(time.Now())
	}
	return dev, err
}

// switchOff works around a driver bug: switching off within the delay after
// switching on still sets gpio-453 high once the delay ends, so it switches
// off again after the delay.
func switchOff(poweredAt time.Time) {
	if err := setAmplifier(false); err != nil {
		log.Printf("audio: %v", err)
	}
	if wait := time.Until(poweredAt.Add(amplifierDelay)); wait > 0 {
		time.Sleep(wait)
		setAmplifier(false)
	}
}

// render adds one period to mix and reports whether the sound has ended.
func (v *playing) render(mix []float64) bool {
	gain := v.Gain
	if ramp := float64(v.RampUp) / float64(time.Second) * Rate; float64(v.frames) < ramp {
		gain *= Decibels(-30 * (1 - float64(v.frames)/ramp))
	}
	for i := range mix {
		if v.pos >= len(v.Clip) {
			if !v.Loop || len(v.Clip) == 0 {
				return true
			}
			v.pos = 0
		}
		mix[i] += float64(v.Clip[v.pos]) * gain
		v.pos++
	}
	v.frames += len(mix)
	return false
}

func encode(buf []byte, mix []float64) {
	for i, s := range mix {
		v := uint32(int32(math.Round(max(-1, min(s, 1)) * math.MaxInt32)))
		for c := range channels {
			o := (i*channels + c) * 4
			buf[o], buf[o+1], buf[o+2], buf[o+3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24)
		}
	}
}
