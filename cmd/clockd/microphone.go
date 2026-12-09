package main

import (
	"encoding/binary"
	"errors"
	"log"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"smart-clock-cfw/internal/audio"
)

// chunkSamples is 32 ms of audio, what ESPHome sends per message.
const chunkSamples = 512

var (
	micSettle = 2500 * time.Millisecond
	micRetry  = 10 * time.Second
)

// The levels in dBFS that the status LEDs follow from dim to full: the
// microphones' floor and loud speech near the clock with the +24 dB gain,
// and quiet and loud parts of a reply.
const (
	micQuiet, micLoud     = -60.0, -25.0
	replyQuiet, replyLoud = -45.0, -15.0
)

type feedMode int

const (
	feedOff feedMode = iota
	feedMic
	feedReply
)

type micReader interface {
	Read(samples []int16) (int, error)
	Close() error
}

type levelLEDs interface{ Level(v float64) }

// micFeed keeps the microphones open while Home Assistant is subscribed to
// the voice assistant, so they have settled when a conversation starts, and
// streams them to Home Assistant while it listens. The LEDs follow the
// microphones' level while it listens and the reply's level while the clock
// speaks. While the speaker sounds it sends silence: the speaker reaches the
// microphones louder than a voice.
type micFeed struct {
	open     func() (micReader, error)
	send     func(data []byte) bool
	leds     levelLEDs
	sounding func() bool
	reply    func() float64
	// file, when set, is sent in place of the microphones at the start of
	// each run, for tests.
	file []int16
	// listener gets the microphones once they have settled, except while
	// the speaker sounds, unless ungated is set for tests.
	listener func(chunk []int16)
	ungated  bool
	// live, when set, replaces the microphones from each replay on, for
	// tests of the wake word.
	live    []int16
	livePos atomic.Int64
	// soundAt is when the speaker last sounded, in Unix nanoseconds.
	soundAt atomic.Int64

	// holding is locked while the microphones are open.
	holding sync.Mutex
	mu      sync.Mutex
	want    bool
	mode    feedMode
	pos     int
	sent    int
	wake    chan struct{}
	settled atomic.Bool
}

func newMicFeed(open func() (micReader, error), send func([]byte) bool, lights levelLEDs, sounding func() bool, reply func() float64) *micFeed {
	return &micFeed{open: open, send: send, leds: lights, sounding: sounding, reply: reply, wake: make(chan struct{}, 1)}
}

func (f *micFeed) setOpen(on bool) {
	f.mu.Lock()
	f.want = on
	f.mu.Unlock()
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

func (f *micFeed) setMode(m feedMode) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m == feedMic && f.mode != feedMic {
		f.pos, f.sent = 0, 0
	}
	f.mode = m
}

// close closes the microphones, which sets their gain back, for the exit.
func (f *micFeed) close() {
	f.setOpen(false)
	f.holding.Lock()
}

func (f *micFeed) ready() bool { return f.settled.Load() }

// echoFree: the speaker has been quiet long enough that the microphones
// hear the room, not the clock's own sound.
func (f *micFeed) echoFree(now time.Time) bool {
	return !f.sounding() && now.Sub(time.Unix(0, f.soundAt.Load())) >= echoGuard
}

func (f *micFeed) replay() { f.livePos.Store(0) }

func (f *micFeed) wanted() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.want
}

func (f *micFeed) run() {
	failing := false
	for {
		for !f.wanted() {
			<-f.wake
		}
		f.holding.Lock()
		mic, err := f.open()
		if err != nil {
			f.holding.Unlock()
			if !failing {
				log.Printf("microphones: %v; trying again every %s", err, micRetry)
			}
			failing = true
			select {
			case <-f.wake:
			case <-time.After(micRetry):
			}
			continue
		}
		failing = false
		log.Printf("microphones open")
		err = f.read(mic)
		f.settled.Store(false)
		if cerr := mic.Close(); err == nil {
			err = cerr
		}
		f.holding.Unlock()
		if err != nil {
			log.Printf("microphones: %v", err)
			time.Sleep(time.Second)
		} else {
			log.Printf("microphones closed")
		}
	}
}

func (f *micFeed) read(mic micReader) error {
	opened := time.Now()
	buf := make([]int16, chunkSamples)
	chunk := make([]int16, 0, chunkSamples)
	for f.wanted() {
		n, err := mic.Read(buf[:chunkSamples-len(chunk)])
		if err != nil {
			return err
		}
		if n == 0 {
			return errors.New("no samples")
		}
		chunk = append(chunk, buf[:n]...)
		if len(chunk) < chunkSamples {
			continue
		}
		if !f.settled.Load() && time.Since(opened) >= micSettle {
			f.settled.Store(true)
		}
		if pos := int(f.livePos.Load()); pos < len(f.live) {
			f.livePos.Store(int64(pos + copy(chunk, f.live[pos:])))
		}
		sounding := f.sounding()
		if sounding {
			f.soundAt.Store(time.Now().UnixNano())
		}
		if f.listener != nil && f.settled.Load() && (!sounding || f.ungated) {
			f.listener(chunk)
		}
		f.feed(chunk)
		chunk = chunk[:0]
	}
	return nil
}

func (f *micFeed) feed(chunk []int16) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch f.mode {
	case feedMic:
		if f.pos < len(f.file) {
			f.pos += copy(chunk, f.file[f.pos:])
		}
		if f.sounding() {
			clear(chunk)
		}
		data := make([]byte, 2*len(chunk))
		for i, v := range chunk {
			binary.LittleEndian.PutUint16(data[2*i:], uint16(v))
		}
		level := audio.Level(chunk)
		if !f.send(data) {
			debugf("voice: microphone chunk %d not sent", f.sent)
		}
		if f.sent%31 == 0 {
			debugf("voice: microphone chunk %d sent, %.1f dBFS", f.sent, level)
		}
		f.sent++
		f.leds.Level(scale(level, micQuiet, micLoud))
	case feedReply:
		f.leds.Level(scale(f.reply(), replyQuiet, replyLoud))
	}
}

func scale(db, quiet, loud float64) float64 {
	return min(max((db-quiet)/(loud-quiet), 0), 1)
}

// readWAV reads the samples of a WAV file of 16-bit mono at 16 kHz. A
// size of 0xFFFFFFFF, as ffmpeg writes into a pipe, means up to the end.
func readWAV(path string) ([]int16, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, errors.New("not a WAV file")
	}
	var format []byte
	for b = b[12:]; len(b) >= 8; {
		id, size := string(b[:4]), int(min(uint64(binary.LittleEndian.Uint32(b[4:])), uint64(len(b)-8)))
		b = b[8:]
		switch id {
		case "fmt ":
			format = b[:size]
		case "data":
			if len(format) < 16 || binary.LittleEndian.Uint16(format) != 1 || binary.LittleEndian.Uint16(format[2:]) != 1 ||
				binary.LittleEndian.Uint32(format[4:]) != audio.MicRate || binary.LittleEndian.Uint16(format[14:]) != 16 {
				return nil, errors.New("not 16-bit mono PCM at 16 kHz")
			}
			samples := make([]int16, size/2)
			for i := range samples {
				samples[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
			}
			return samples, nil
		}
		b = b[min(size+size%2, len(b)):]
	}
	return nil, errors.New("no data chunk")
}
