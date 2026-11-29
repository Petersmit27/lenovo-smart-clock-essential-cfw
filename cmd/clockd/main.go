// Command clockd replaces the stock clock face: it shows the time, keeps it
// synced and dims the display with the light sensor.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"smart-clock-cfw/internal/brightness"
	"smart-clock-cfw/internal/buttons"
	"smart-clock-cfw/internal/display"
	"smart-clock-cfw/internal/settings"
	"smart-clock-cfw/internal/timesync"
)

const settingsPath = "/data/cfw/settings.json"

// buildDate is set with -ldflags "-X main.buildDate=YYYY-MM-DD".
var buildDate = "2026-01-01"

func main() {
	verbose := flag.Bool("debug", false, "log every display write, light reading and key event")
	flag.Parse()
	log.SetFlags(log.Ldate | log.Ltime | log.LUTC)
	debugf := func(format string, args ...any) {
		if *verbose {
			log.Printf(format, args...)
		}
	}

	built, err := time.Parse(time.DateOnly, buildDate)
	if err != nil {
		log.Fatalf("build date: %v", err)
	}
	trusted := !time.Now().Before(built)
	log.Printf("clockd starting, build date %s, system time %s", buildDate, time.Now().UTC().Format(time.RFC3339))

	s := loadSettings(settings.Defaults())
	settingsStamp := fileStamp(settingsPath)

	stopStockServices()

	disp, err := display.Open()
	if err != nil {
		log.Fatalf("display: %v", err)
	}

	keys := make(chan buttons.Event, 8)
	muted := false
	if keypad, err := buttons.Open(); err != nil {
		log.Printf("buttons: %v", err)
	} else {
		if muted, err = buttons.IsDown(keypad, buttons.Mute); err != nil {
			log.Printf("buttons: %v", err)
		}
		go func() { log.Printf("buttons: %v", buttons.Read(keypad, keys)) }()
	}
	log.Printf("mute switch %s", onOff(muted))

	sensor, err := brightness.Sensor()
	if err != nil {
		log.Printf("light sensor: %v", err)
	}
	var dimmer brightness.Controller
	level := brightness.Curve[6].Brightness

	resync := make(chan string, 1)
	synced := make(chan struct{})
	go timesync.Run(s.TimeServer, built, resync, synced)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)

	var shown display.Frame
	var shownLevel display.Brightness
	var lightFailing, displayFailing bool
	valid := timeValid(time.Now(), built, trusted)
	log.Printf("time valid: %t", valid)
	last, justSynced := time.Now(), false
	for wakes := 0; ; {
		now := time.Now()
		if jump := now.Round(0).Sub(last.Round(0)) - now.Sub(last); jump.Abs() > 2*time.Second && !justSynced {
			log.Printf("system time jumped by %s, syncing", jump.Round(time.Millisecond))
			requestSync(resync, s.TimeServer)
		}
		last, justSynced = now, false
		if v := timeValid(now, built, trusted); v != valid {
			valid = v
			log.Printf("time valid: %t", valid)
		}

		everySecond := wakes%2 == 0
		if everySecond && sensor != "" {
			lux, err := brightness.ReadLux(sensor)
			logFailure(&lightFailing, "light sensor", err)
			if err == nil {
				b := dimmer.Update(lux, s.DisplayOffBelowLux, s.BrightnessOffset)
				debugf("light %.1f lux, step %d", lux, dimmer.Step())
				if b != level {
					log.Printf("brightness %s (light %.1f lux, step %d, offset %d)", b, lux, dimmer.Step(), s.BrightnessOffset)
					level = b
				}
			}
		}
		if everySecond {
			if stamp := fileStamp(settingsPath); stamp != settingsStamp {
				settingsStamp = stamp
				old := s
				s = loadSettings(s)
				if s.TimeServer != old.TimeServer {
					requestSync(resync, s.TimeServer)
				}
			}
		}

		frame := face(now.In(s.Location), valid, s.TimeFormat == "12h", muted)
		if frame != shown || level != shownLevel || everySecond {
			logFailure(&displayFailing, "display", disp.Show(frame, level))
			debugf("display % x / % x, control %02x", frame[0], frame[1], level.ControlByte())
			shown, shownLevel = frame, level
		}

		halfSecond := 500 * time.Millisecond
		wake := time.NewTimer(halfSecond - time.Duration(now.Nanosecond())%halfSecond)
		select {
		case <-wake.C:
			wakes++
		case ev := <-keys:
			debugf("key %s down=%t at %s", ev.Key, ev.Down, ev.Time.UTC().Format(time.RFC3339Nano))
			if ev.Key == buttons.Mute {
				muted = ev.Down
				log.Printf("mute switch %s", onOff(muted))
			}
		case <-synced:
			trusted, justSynced = true, true
		case sig := <-stop:
			log.Printf("%s, clearing the display", sig)
			disp.Show(display.Frame{}, display.Off)
			disp.Close()
			return
		}
		wake.Stop()
	}
}

// logFailure logs only when something starts or stops failing.
func logFailure(failing *bool, what string, err error) {
	if err != nil && !*failing {
		log.Printf("%s: %v", what, err)
	} else if err == nil && *failing {
		log.Printf("%s works again", what)
	}
	*failing = err != nil
}

// requestSync replaces a request that timesync has not picked up yet.
func requestSync(resync chan string, server string) {
	select {
	case <-resync:
	default:
	}
	resync <- server
}

func loadSettings(previous settings.Settings) settings.Settings {
	s, problems, err := settings.Load(settingsPath)
	if err != nil {
		log.Printf("settings: %v; keeping the previous settings", err)
		return previous
	}
	for _, p := range problems {
		log.Printf("settings: %s; using the default", p)
	}
	log.Printf("settings: time_format %s, time_zone %q (%s), time_server %q, brightness_offset %d, display_off_below_lux %g",
		s.TimeFormat, s.TimeZone, s.Location, s.TimeServer, s.BrightnessOffset, s.DisplayOffBelowLux)
	return s
}

// fileStamp changes when the file is written or replaced.
func fileStamp(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprint(info.ModTime(), info.Size())
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}
