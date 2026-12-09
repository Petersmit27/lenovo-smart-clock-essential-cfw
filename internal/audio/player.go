// Package audio plays sounds on the speaker through the ALSA kernel interface.
package audio

import (
	"log"
	"math"
	"sync/atomic"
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

// Player plays one sound at a time, and streams while no sound plays. The
// amplifier is on only while something plays.
type Player struct {
	requests  chan request
	done      chan struct{}
	amplifier func(on bool) error
	open      func() (device, error)
	lateJob   time.Duration
	sounding  atomic.Bool
	// level holds the bits of the announcement's level.
	level atomic.Uint64
}

type device interface {
	write(frames []byte) error
	drain() error
	close()
}

type request struct {
	sound      *Sound
	stream     *stream
	stopStream bool
	slot       int
	holdMedia  *bool
	streamGain *float64
	off        bool
	quit       bool
}

// The stream slots. An announcement plays over the media, which waits for
// it unread.
const (
	Media = iota
	Announcement
)

// stream is audio that arrives while it plays, mono at Rate.
type stream struct {
	slot    int
	samples <-chan []float32
	buf     []float32
	done    chan struct{}
	// power is the mean square of the samples of the last period.
	power float64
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

// PlayStream plays samples, mono at Rate, in slot whenever no sound plays: a
// sound takes the speaker and the stream waits for it, unread. It replaces
// the slot's stream, if any. Until the first samples arrive the amplifier
// stays as it is; a gap later plays as silence. The returned channel is
// closed once the stream has played to the end of samples, or was replaced,
// stopped or dropped because the speaker failed.
func (p *Player) PlayStream(slot int, samples <-chan []float32) <-chan struct{} {
	s := &stream{slot: slot, samples: samples, done: make(chan struct{})}
	p.requests <- request{stream: s}
	return s.done
}

func (p *Player) StopStream(slot int) { p.requests <- request{stopStream: true, slot: slot} }

// HoldMedia leaves the media stream unread while on, as a pause that keeps
// its source waiting.
func (p *Player) HoldMedia(on bool) { p.requests <- request{holdMedia: &on} }

// SetStreamGain sets the gain of streams, this one and later ones.
func (p *Player) SetStreamGain(gain float64) { p.requests <- request{streamGain: &gain} }

// SwitchOff switches the amplifier off unless a sound plays, for when
// another program left it on.
func (p *Player) SwitchOff() { p.requests <- request{off: true} }

// Sounding reports whether the speaker is open: something plays, or has
// just played.
func (p *Player) Sounding() bool { return p.sounding.Load() }

// AnnouncementLevel is the level of the announcement's last period in
// dBFS, before the stream gain; -120 while none plays.
func (p *Player) AnnouncementLevel() float64 { return math.Float64frombits(p.level.Load()) }

// Close stops the sound and switches the amplifier off.
func (p *Player) Close() {
	p.requests <- request{quit: true}
	<-p.done
}

func Decibels(db float64) float64 { return math.Pow(10, db/20) }

func (p *Player) run() {
	defer close(p.done)
	var current *playing
	var streams [2]*stream
	var held bool
	var streamGain float64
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
	p.level.Store(math.Float64bits(-120))
	closeDevice := func() {
		p.level.Store(math.Float64bits(-120))
		if dev != nil {
			dev.close()
			dev = nil
			p.sounding.Store(false)
			switchOff()
			log.Printf("audio: amplifier off")
		}
	}
	endStream := func(slot int) {
		if s := streams[slot]; s != nil {
			close(s.done)
			streams[slot] = nil
		}
	}
	endStreams := func() {
		endStream(Media)
		endStream(Announcement)
	}
	audible := func() *stream {
		if s := streams[Announcement]; s != nil || held {
			return s
		}
		return streams[Media]
	}
	// waiting: nothing to write now. A stream without samples waits with
	// the device closed, so a stream that never starts leaves the
	// amplifier off.
	waiting := func() bool {
		s := audible()
		return current == nil && (s == nil || dev == nil && len(s.buf) == 0)
	}
	buf := make([]byte, periodFrames*frameBytes)
	mix := make([]float64, periodFrames)
	apply := func(r request) bool {
		switch {
		case r.stream != nil:
			endStream(r.stream.slot)
			streams[r.stream.slot] = r.stream
		case r.stopStream:
			endStream(r.slot)
		case r.holdMedia != nil:
			held = *r.holdMedia
		case r.streamGain != nil:
			streamGain = *r.streamGain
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
		if waiting() {
			closeDevice()
			var samples <-chan []float32
			s := audible()
			if s != nil {
				samples = s.samples
			}
			select {
			case r := <-p.requests:
				running = apply(r)
			case b, ok := <-samples:
				if s.buf = b; !ok {
					endStream(s.slot)
				}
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
			endStreams()
			closeDevice()
			if lateOff != nil {
				<-lateOff
				p.switchAmplifier(false)
			}
			return
		}
		if waiting() {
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
				endStreams()
				current = retry(current)
				continue
			}
			lead = leadPeriods
			p.sounding.Store(true)
			log.Printf("audio: amplifier on")
		}
		clear(mix)
		var ended *stream
		switch s := audible(); {
		case lead > 0:
			lead--
		case current != nil:
			if current.render(mix) {
				current = nil
			}
		case s.render(mix, streamGain):
			ended = s
		}
		level := -120.0
		if s := audible(); current == nil && s != nil && s.slot == Announcement && s.power > 0 {
			level = max(level, 10*math.Log10(s.power))
		}
		p.level.Store(math.Float64bits(level))
		encode(buf, mix)
		if err := dev.write(buf); err != nil {
			log.Printf("audio: write: %v", err)
			closeDevice()
			endStreams()
			current = retry(current)
			continue
		}
		if ended != nil {
			endStream(ended.slot)
		}
		if current == nil && audible() == nil {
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

// render adds one period of the stream to mix, silence where no samples
// have arrived yet, and reports whether the stream has ended.
func (s *stream) render(mix []float64, gain float64) bool {
	s.power = 0
	for i := 0; i < len(mix); {
		if len(s.buf) == 0 {
			select {
			case b, ok := <-s.samples:
				if !ok {
					return true
				}
				s.buf = b
				continue
			default:
				return false
			}
		}
		n := min(len(mix)-i, len(s.buf))
		for j, v := range s.buf[:n] {
			mix[i+j] += float64(v) * gain
			s.power += float64(v) * float64(v) / float64(len(mix))
		}
		i += n
		s.buf = s.buf[n:]
	}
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
