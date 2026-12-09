// Package audio plays sounds on the speaker through the ALSA kernel interface.
package audio

import (
	"log"
	"math"
	"time"
)

const (
	Rate         = 48000
	channels     = 2
	frameBytes   = channels * 4
	periodFrames = 1024
	periods      = 4
	// The amplifier needs about 70 ms from gpio-453 rising to full sound, so
	// a sound starts after one buffer of silence (85 ms).
	leadPeriods = periods
	// A first "Dummy Power" on starts a delayed job in the driver that sets
	// gpio-453 high 2.3 to 2.7 s later, also after an off in between.
	lateJob = 3500 * time.Millisecond
)

var retryEvery = time.Second

// Sound is a mono clip at Rate, samples from -1 to 1, played on both channels.
type Sound struct {
	Clip []float32
	// Gain multiplies the samples; 1 plays them at full scale.
	Gain float64
	Loop bool
	// RampUp raises the gain from 30 dB below Gain to Gain over this time.
	RampUp time.Duration
}

// Player plays one sound at a time. The amplifier is on only while a sound
// plays.
type Player struct {
	requests  chan request
	done      chan struct{}
	amplifier func(on bool) error
	open      func() (device, error)
	lateJob   time.Duration
}

type device interface {
	write(frames []byte) error
	drain() error
	close()
}

type request struct {
	sound *Sound
	off   bool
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
	return start(setAmplifier, openSpeaker, lateJob)
}

func start(amplifier func(bool) error, open func() (device, error), lateJob time.Duration) *Player {
	p := &Player{requests: make(chan request, 8), done: make(chan struct{}), amplifier: amplifier, open: open, lateJob: lateJob}
	go p.run()
	return p
}

// Play replaces the sound that is playing, if any.
func (p *Player) Play(s Sound) { p.requests <- request{sound: &s} }

func (p *Player) Stop() { p.requests <- request{} }

// SwitchOff switches the amplifier off unless a sound plays, for when
// another program left it on.
func (p *Player) SwitchOff() { p.requests <- request{off: true} }

// Close stops the sound and switches the amplifier off.
func (p *Player) Close() {
	p.requests <- request{quit: true}
	<-p.done
}

func Decibels(db float64) float64 { return math.Pow(10, db/20) }

func (p *Player) run() {
	defer close(p.done)
	var current *playing
	var dev device
	var lead int
	var lateOff <-chan time.Time
	poweredAt := time.Now()
	switchOff := func() {
		p.switchAmplifier(false)
		if wait := time.Until(poweredAt.Add(p.lateJob)); wait > 0 {
			lateOff = time.After(wait)
		}
	}
	switchOff()
	closeDevice := func() {
		if dev != nil {
			dev.close()
			dev = nil
			switchOff()
			log.Printf("audio: amplifier off")
		}
	}
	buf := make([]byte, periodFrames*frameBytes)
	mix := make([]float64, periodFrames)
	apply := func(r request) bool {
		switch {
		case r.off:
			if dev == nil {
				poweredAt = time.Now()
				switchOff()
			}
		case r.sound != nil:
			current = &playing{Sound: *r.sound}
		default:
			current = nil
		}
		return !r.quit
	}
	for {
		running := true
		if current == nil {
			closeDevice()
			select {
			case r := <-p.requests:
				running = apply(r)
			case <-lateOff:
				lateOff = nil
				p.switchAmplifier(false)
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
			if lateOff != nil {
				<-lateOff
				p.switchAmplifier(false)
			}
			return
		}
		if current == nil {
			continue
		}
		if dev == nil {
			lateOff = nil
			poweredAt = time.Now()
			var err error
			if dev, err = p.switchOn(); err != nil {
				dev = nil
				log.Printf("audio: %v", err)
				switchOff()
				current = retry(current)
				continue
			}
			lead = leadPeriods
			log.Printf("audio: amplifier on")
		}
		clear(mix)
		if lead > 0 {
			lead--
		} else if current.render(mix) {
			current = nil
		}
		encode(buf, mix)
		if err := dev.write(buf); err != nil {
			log.Printf("audio: write: %v", err)
			closeDevice()
			current = retry(current)
			continue
		}
		if current == nil {
			dev.drain()
		}
	}
}

// retry keeps a looped sound, the alarm, after a failure and waits before
// the next try; any other sound is dropped.
func retry(current *playing) *playing {
	if current == nil || !current.Loop {
		return nil
	}
	time.Sleep(retryEvery)
	return current
}

// switchOn writes "Dummy Power" on twice: the first write only starts the
// driver's delayed job, the second sets gpio-453 high at once.
func (p *Player) switchOn() (device, error) {
	for range 2 {
		if err := p.amplifier(true); err != nil {
			return nil, err
		}
	}
	return p.open()
}

func (p *Player) switchAmplifier(on bool) {
	if err := p.amplifier(on); err != nil {
		log.Printf("audio: %v", err)
	}
}

func setAmplifier(on bool) error {
	var v uint32
	if on {
		v = 1
	}
	return setControl("Dummy Power", v)
}

func openSpeaker() (device, error) {
	dev, err := openPCM(pcmConfig{path: speakerPath, format: formatS32LE, channels: channels, rate: Rate, periodFrames: periodFrames, periods: periods})
	if err != nil {
		return nil, err
	}
	return dev, nil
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
