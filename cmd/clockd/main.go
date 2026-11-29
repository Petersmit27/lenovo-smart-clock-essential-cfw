// Command clockd replaces the stock clock face: it shows the time, keeps it
// synced, dims the display with the light sensor and rings alarms.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"smart-clock-cfw/internal/audio"
	"smart-clock-cfw/internal/brightness"
	"smart-clock-cfw/internal/buttons"
	"smart-clock-cfw/internal/display"
	"smart-clock-cfw/internal/settings"
	"smart-clock-cfw/internal/tap"
	"smart-clock-cfw/internal/timesync"
)

const settingsPath = "/data/cfw/settings.json"

// buildDate is set with -ldflags "-X main.buildDate=YYYY-MM-DD".
var buildDate = "2026-01-01"

var verbose = flag.Bool("debug", false, "log every display write, light reading, key event, press and night light level")

func debugf(format string, args ...any) {
	if *verbose {
		log.Printf(format, args...)
	}
}

func main() {
	flag.Parse()
	log.SetFlags(log.Ldate | log.Ltime | log.LUTC)

	built, err := time.Parse(time.DateOnly, buildDate)
	if err != nil {
		log.Fatalf("build date: %v", err)
	}
	trusted := !time.Now().Before(built)
	log.Printf("clockd starting, build date %s, system time %s", buildDate, time.Now().UTC().Format(time.RFC3339))

	c := &alarmClock{s: loadSettings(settings.Defaults()), chime: chime(), beep: beep(), lightLevel: -1}
	settingsStamp := fileStamp(settingsPath)
	c.save = func() {
		if err := settings.Save(settingsPath, c.s); err != nil {
			log.Printf("settings: %v", err)
		}
		settingsStamp = fileStamp(settingsPath)
	}

	stopStockServices()

	disp, err := display.Open()
	if err != nil {
		log.Fatalf("display: %v", err)
	}
	c.player = audio.Start()

	keys := make(chan buttons.Event, 8)
	muted := false
	if keypad, err := openInput("gpio_keypad"); err != nil {
		log.Printf("buttons: %v", err)
	} else {
		if muted, err = buttons.IsDown(keypad, buttons.Mute); err != nil {
			log.Printf("buttons: %v", err)
		}
		go func() { log.Printf("buttons: %v", buttons.Read(keypad, keys)) }()
	}
	log.Printf("mute switch %s", onOff(muted))
	var presses buttons.Presses

	taps := make(chan time.Time, 1)
	if accel, err := openInput("accelerometer"); err != nil {
		log.Printf("accelerometer: %v", err)
	} else {
		if err := os.WriteFile("/sys/class/input/"+filepath.Base(accel.Name())+"/device/enable", []byte("1"), 0); err != nil {
			log.Printf("accelerometer: %v", err)
		}
		go func() { log.Printf("accelerometer: %v", tap.Read(accel, taps)) }()
	}

	sensor, err := brightness.Sensor()
	if err != nil {
		log.Printf("light sensor: %v", err)
	}
	var dimmer brightness.Controller
	level := brightness.Curve[6].Brightness

	resync := make(chan string, 1)
	synced := make(chan struct{})
	go timesync.Run(c.s.TimeServer, built, resync, synced)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)

	var shown display.Frame
	var shownLevel display.Brightness
	var lightFailing, displayFailing bool
	now := time.Now()
	valid := timeValid(now, built, trusted)
	log.Printf("time valid: %t", valid)
	if valid {
		c.checkedUntil = checkFrom(now, c.s.LastAlarm)
	}
	last, justSynced := now, false
	for wakes := 0; ; {
		now = time.Now()
		if jump := now.Round(0).Sub(last.Round(0)) - now.Sub(last); jump.Abs() > 2*time.Second && !justSynced {
			log.Printf("system time jumped by %s, syncing", jump.Round(time.Millisecond))
			requestSync(resync, c.s.TimeServer)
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
				b := dimmer.Update(lux, c.s.DisplayOffBelowLux, c.s.BrightnessOffset)
				debugf("light %.1f lux, step %d", lux, dimmer.Step())
				if b != level {
					log.Printf("brightness %s (light %.1f lux, step %d, offset %d)", b, lux, dimmer.Step(), c.s.BrightnessOffset)
					level = b
				}
			}
		}
		if everySecond {
			if stamp := fileStamp(settingsPath); stamp != settingsStamp {
				settingsStamp = stamp
				old := c.s
				c.s = loadSettings(c.s)
				if c.s.TimeServer != old.TimeServer {
					requestSync(resync, c.s.TimeServer)
				}
			}
		}

		for _, p := range presses.Held(now) {
			debugf("press %s %s", p.Key, p.Kind)
			c.press(p, now)
		}
		c.tick(now, valid)

		frame := c.frame(now, valid, muted)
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
			debugf("key %s down=%t", ev.Key, ev.Down)
			if ev.Key == buttons.Mute {
				muted = ev.Down
				log.Printf("mute switch %s", onOff(muted))
			}
			for _, p := range presses.Event(ev) {
				debugf("press %s %s", p.Key, p.Kind)
				c.press(p, ev.Received)
			}
		case t := <-taps:
			log.Printf("tap")
			c.tap(t)
		case <-synced:
			trusted, justSynced = true, true
		case sig := <-stop:
			log.Printf("%s, clearing the display, switching off the night light and the amplifier", sig)
			disp.Show(display.Frame{}, display.Off)
			disp.Close()
			os.WriteFile(nightLightPath, []byte("0"), 0)
			c.player.Close()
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
	log.Printf("settings: volume %d, snooze_minutes %d, ring_timeout_minutes %d, night_light_level %d, wake_light %t, wake_light_minutes %d",
		s.Volume, s.SnoozeMinutes, s.RingTimeoutMinutes, s.NightLightLevel, s.WakeLight, s.WakeLightMinutes)
	for i, a := range s.Alarms {
		log.Printf("settings: alarm %d %s", i+1, describe(a))
	}
	return s
}

// openInput opens the event device of the input device with this name.
func openInput(name string) (*os.File, error) {
	names, _ := filepath.Glob("/sys/class/input/event*/device/name")
	for _, p := range names {
		if n, _ := os.ReadFile(p); strings.TrimSpace(string(n)) == name {
			return os.Open("/dev/input/" + filepath.Base(filepath.Dir(filepath.Dir(p))))
		}
	}
	return nil, fmt.Errorf("no input device named %s", name)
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
