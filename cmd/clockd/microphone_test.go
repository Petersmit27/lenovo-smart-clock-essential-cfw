package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"smart-clock-cfw/internal/audio"
)

// fakeMic gives periods of 256 samples of a square wave of value, one
// every millisecond.
type fakeMic struct {
	value  atomic.Int32
	closed chan struct{}
}

func (m *fakeMic) Read(samples []int16) (int, error) {
	time.Sleep(time.Millisecond)
	select {
	case <-m.closed:
		return 0, errors.New("closed")
	default:
	}
	n := min(len(samples), 256)
	for i := range n {
		samples[i] = int16(m.value.Load()) * int16(1-2*(i%2))
	}
	return n, nil
}

func (m *fakeMic) Close() error {
	close(m.closed)
	return nil
}

type levels struct {
	mu   sync.Mutex
	seen []float64
}

func (l *levels) Level(v float64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seen = append(l.seen, v)
}

func (l *levels) last() (float64, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.seen) == 0 {
		return math.NaN(), 0
	}
	return l.seen[len(l.seen)-1], len(l.seen)
}

func TestMicFeed(t *testing.T) {
	micSettle = 50 * time.Millisecond
	t.Cleanup(func() { micSettle = 2500 * time.Millisecond })
	opened := make(chan *fakeMic, 4)
	sent := make(chan []byte, 1000)
	var sounding atomic.Bool
	lights := &levels{}
	f := newMicFeed(func() (micReader, error) {
		m := &fakeMic{closed: make(chan struct{})}
		m.value.Store(1000)
		opened <- m
		return m, nil
	}, func(b []byte) bool {
		sent <- b
		return true
	}, lights, sounding.Load, func() float64 { return -30 })
	f.file = []int16{7, 7, 7}
	go f.run()

	if f.ready() {
		t.Error("ready before it was opened")
	}
	f.setOpen(true)
	m := <-opened
	time.Sleep(100 * time.Millisecond)
	if !f.ready() || len(sent) != 0 {
		t.Fatalf("ready %t, %d chunks sent before a run", f.ready(), len(sent))
	}

	f.setMode(feedMic)
	first := <-sent
	if len(first) != 2*chunkSamples || binary.LittleEndian.Uint16(first) != 7 || int16(binary.LittleEndian.Uint16(first[6:])) != -1000 {
		t.Errorf("first chunk: %d bytes starting % x", len(first), first[:8])
	}
	if b := <-sent; binary.LittleEndian.Uint16(b) != 1000 {
		t.Error("the file was sent twice in one run")
	}
	if v, _ := lights.last(); math.Abs(v-scale(-30.3, micQuiet, micLoud)) > 0.01 {
		t.Errorf("level %.2f for a loud chunk", v)
	}
	sounding.Store(true)
	drain(sent)
	if b := <-sent; !bytes.Equal(b, make([]byte, 2*chunkSamples)) {
		t.Error("the microphones were sent while the speaker sounded")
	}

	f.setMode(feedReply)
	drain(sent)
	time.Sleep(20 * time.Millisecond)
	if len(sent) != 0 {
		t.Error("audio sent while the reply plays")
	}
	if v, _ := lights.last(); math.Abs(v-0.5) > 1e-9 {
		t.Errorf("reply level %.2f, want 0.5", v)
	}
	f.setMode(feedOff)
	_, n := lights.last()
	time.Sleep(20 * time.Millisecond)
	if _, after := lights.last(); after != n {
		t.Error("the LEDs follow a level while no run is on")
	}

	f.setMode(feedMic)
	sounding.Store(false)
	drain(sent)
	f.close()
	select {
	case <-m.closed:
	default:
		t.Error("the microphones are open after close")
	}
	if f.ready() {
		t.Error("ready after close")
	}
}

func drain(c chan []byte) {
	for len(c) > 0 {
		<-c
	}
}

func TestReadWAV(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.wav")
	samples := []int16{0, 1, -1, math.MaxInt16, math.MinInt16}
	var b bytes.Buffer
	audio.WriteWAV(&b, samples, audio.MicRate)
	os.WriteFile(path, b.Bytes(), 0o644)
	got, err := readWAV(path)
	if err != nil || !slices.Equal(got, samples) {
		t.Errorf("%v %v", got, err)
	}
	piped := slices.Clone(b.Bytes())
	copy(piped[4:], "\xff\xff\xff\xff")
	copy(piped[40:], "\xff\xff\xff\xff")
	os.WriteFile(path, piped, 0o644)
	if got, err := readWAV(path); err != nil || !slices.Equal(got, samples) {
		t.Errorf("sizes of 0xFFFFFFFF: %v %v", got, err)
	}
	b.Reset()
	audio.WriteWAV(&b, samples, 48000)
	os.WriteFile(path, b.Bytes(), 0o644)
	if _, err := readWAV(path); err == nil {
		t.Error("48 kHz taken")
	}
	os.WriteFile(path, []byte("RIFF\x04\x00\x00\x00WAVEdata\xff\xff\xff\xff\x01"), 0o644)
	if _, err := readWAV(path); err == nil {
		t.Error("a data chunk without a format taken")
	}
}
