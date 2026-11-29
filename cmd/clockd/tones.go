package main

import (
	"math"

	"smart-clock-cfw/internal/audio"
)

// chime is the alarm sound: a rising A major arpeggio, then silence, 2 s in
// all, played in a loop.
func chime() []float32 {
	clip := make([]float32, 2*audio.Rate)
	for i, freq := range []float64{880, 1108.73, 1318.51} {
		addNote(clip[i*audio.Rate/4:], freq)
	}
	return normalize(clip)
}

// beep is the sound for a volume change.
func beep() []float32 {
	clip := make([]float32, audio.Rate*3/10)
	addNote(clip, 1318.51)
	return normalize(clip)
}

// addNote adds a bell-like note: a 5 ms attack, then a decay with a time
// constant of 250 ms, with a soft second harmonic.
func addNote(clip []float32, freq float64) {
	for i := range clip {
		t := float64(i) / audio.Rate
		envelope := min(1, t/0.005) * math.Exp(-t/0.25)
		clip[i] += float32(envelope * (math.Sin(2*math.Pi*freq*t) + 0.3*math.Sin(4*math.Pi*freq*t)))
	}
}

func normalize(clip []float32) []float32 {
	var peak float32
	for _, s := range clip {
		peak = max(peak, s, -s)
	}
	for i := range clip {
		clip[i] /= peak
	}
	return clip
}

// volumeGain maps volume 1 to 10 onto a peak level of -45 to -9 dBFS in
// steps of 4 dB.
func volumeGain(volume int) float64 {
	return audio.Decibels(float64(-45 + 4*(volume-1)))
}
