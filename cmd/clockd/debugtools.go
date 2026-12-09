package main

import (
	"bytes"
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"time"

	"smart-clock-cfw/internal/audio"
	"smart-clock-cfw/internal/leds"
	"smart-clock-cfw/internal/settings"
)

var (
	recordPath  = flag.String("record", "", "record the microphones to this WAV file, print the level of each half second and exit")
	recordFor   = flag.Duration("record-for", 5*time.Second, "length of the -record recording")
	showLEDs    = flag.Bool("show-leds", false, "show each status LED pattern for a few seconds and exit")
	micFile     = flag.String("mic-file", "", "send this WAV file, 16-bit mono at 16 kHz, in place of the microphones at the start of each voice assistant run")
	wakeFile    = flag.String("wake-file", "", "on SIGUSR2, replace the microphones with this WAV file, 16-bit mono at 16 kHz, for the wake word and Home Assistant")
	wakeUngated = flag.Bool("wake-ungated", false, "feed the wake word the microphones also while the speaker sounds, and log what it hears then")
	playSounds  = flag.Bool("play-wake-sounds", false, "play each wake sound at the media volume from the settings file and exit; only while nothing else plays")
)

func init() {
	for _, name := range []string{"record", "record-for", "show-leds", "mic-file", "wake-file", "wake-ungated", "play-wake-sounds"} {
		f := flag.Lookup(name)
		f.Usage = "for tests: " + f.Usage
	}
}

func recordMic(path string, length time.Duration) error {
	mic, err := audio.OpenMic()
	if err != nil {
		return err
	}
	samples := make([]int16, 0, int(length.Seconds()*audio.MicRate))
	buf := make([]int16, 256)
	for len(samples) < cap(samples) {
		n, err := mic.Read(buf)
		if err != nil {
			mic.Close()
			return err
		}
		samples = append(samples, buf[:min(n, cap(samples)-len(samples))]...)
	}
	if err := mic.Close(); err != nil {
		return err
	}
	for i := 0; i < len(samples); i += audio.MicRate / 2 {
		fmt.Printf("%4.1f s %6.1f dBFS\n", float64(i)/audio.MicRate, audio.Level(samples[i:min(i+audio.MicRate/2, len(samples))]))
	}
	var b bytes.Buffer
	audio.WriteWAV(&b, samples, audio.MicRate)
	return os.WriteFile(path, b.Bytes(), 0o644)
}

// ledWriter writes every frame to the log with -debug, because the LEDs can
// only be seen at the clock.
func ledWriter() func([12]byte) error {
	if !*verbose {
		return leds.WriteFile
	}
	return func(f [12]byte) error {
		log.Printf("status LEDs % x", f)
		return leds.WriteFile(f)
	}
}

func playWakeSounds() {
	s, _, err := settings.Load(settingsPath)
	if err != nil {
		log.Printf("settings: %v; media volume %d", err, s.MediaVolume)
	}
	p := audio.Start()
	for _, name := range settings.WakeSounds {
		if clip := wakeSounds[name]; clip != nil {
			log.Printf("wake sound %s at media volume %d", name, s.MediaVolume)
			p.Play(audio.Sound{Clip: clip, Gain: wakeGain(s.MediaVolume)})
			time.Sleep(2 * time.Second)
		}
	}
	p.Close()
}

func showLEDPatterns() {
	l := leds.Start(ledWriter())
	for _, step := range []struct {
		pattern leds.Pattern
		level   bool
	}{{leds.Steady, false}, {leds.Sweep, false}, {leds.Pulse, false}, {leds.Steady, true}, {leds.Pulse, true}, {leds.Error, false}} {
		log.Printf("status LEDs: %s, following a level: %t", step.pattern, step.level)
		l.Show(step.pattern)
		for start := time.Now(); time.Since(start) < 4*time.Second; time.Sleep(20 * time.Millisecond) {
			if step.level {
				l.Level((1 - math.Cos(math.Pi*time.Since(start).Seconds())) / 2)
			}
		}
	}
	l.Close()
	log.Printf("status LEDs: off")
}
