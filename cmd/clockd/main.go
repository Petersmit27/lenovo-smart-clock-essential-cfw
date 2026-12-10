// The clock's CA bundle is from 2022, so clockd uses the roots it embeds.
//go:debug x509usefallbackroots=1

// Command clockd replaces the stock clock face: it shows the time, keeps it
// synced, dims the display with the light sensor, rings alarms and shows the
// weather.
package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"time"

	"smart-clock-cfw/internal/audio"
	"smart-clock-cfw/internal/brightness"
	"smart-clock-cfw/internal/buttons"
	"smart-clock-cfw/internal/display"
	"smart-clock-cfw/internal/esphome"
	"smart-clock-cfw/internal/leds"
	"smart-clock-cfw/internal/mdns"
	"smart-clock-cfw/internal/settings"
	"smart-clock-cfw/internal/tap"
	"smart-clock-cfw/internal/timesync"
	"smart-clock-cfw/internal/weather"
	"smart-clock-cfw/internal/wifi"

	_ "golang.org/x/crypto/x509roots/fallback"
)

const settingsPath = "/data/cfw/settings.json"

// buildDate is set with -ldflags "-X main.buildDate=YYYY-MM-DD".
var buildDate = "2026-01-01"

var verbose = flag.Bool("debug", false, "log every display write, light reading, key event, press, night light level and status LED frame")

func debugf(format string, args ...any) {
	if *verbose {
		log.Printf(format, args...)
	}
}

func main() {
	flag.Parse()
	log.SetFlags(log.Ldate | log.Ltime | log.LUTC)
	if *verbose {
		log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds | log.LUTC)
	}
	if *recordPath != "" {
		if err := recordMic(*recordPath, *recordFor); err != nil {
			log.Fatalf("record: %v", err)
		}
		return
	}
	if *showLEDs {
		showLEDPatterns()
		return
	}
	if *playSounds {
		playWakeSounds()
		return
	}

	built, err := time.Parse(time.DateOnly, buildDate)
	if err != nil {
		log.Fatalf("build date: %v", err)
	}
	trusted := !time.Now().Before(built)
	log.Printf("clockd starting, build date %s, system time %s", buildDate, time.Now().UTC().Format(time.RFC3339))

	c := &alarmClock{s: loadSettings(settings.Defaults()), chime: chime(), beep: beep(), lightLevel: -1}
	settingsStamp := fileStamp(settingsPath)
	c.save = func() error {
		c.saveAt = time.Time{}
		err := settings.Save(settingsPath, c.s)
		if err != nil {
			log.Printf("settings: %v", err)
		}
		settingsStamp = fileStamp(settingsPath)
		return err
	}

	stopStockServices()
	lights := leds.Start(ledWriter())
	speaker := audio.Start()
	c.player = speaker
	c.media = newMediaPlayer(speaker)
	go keepCastStopped(lights, speaker)
	go keepFallbackDNS()

	disp, err := display.Open()
	if err != nil {
		log.Fatalf("display: %v", err)
	}
	os.Remove(uploadPath)
	os.Remove(partPath)
	os.RemoveAll(wakeStage)
	os.RemoveAll(wakeStage + ".part")

	wifiConf := cmp.Or(os.Getenv("CLOCKD_WIFI_CONF"), wifi.ConfPath)
	if wifiConf != wifi.ConfPath {
		log.Printf("Wi-Fi configuration %s, for tests: wpa_supplicant is not told about changes", wifiConf)
	}
	setup := false
	setupStart, setupDone := make(chan struct{}, 1), make(chan struct{})
	go runSetup(wifiConf, setupStart, setupDone)
	startSetup := func(why string) {
		if !setup {
			log.Printf("setup: %s, starting the setup hotspot", why)
			setup = true
			setupStart <- struct{}{}
		}
	}
	if !wifi.Configured(wifiConf) {
		startSetup("no Wi-Fi network configured")
	}
	ui := &webUI{requests: make(chan request), wifiConf: wifiConf, login: loadLogin(sessionsPath), scan: wifi.Scan}
	mac := wlanMAC()
	voiceIn := make(chan esphome.VoiceMessage, 16)
	ha := loadHomeAssistant(homeAssistantPath, homeAssistantAddr, homeAssistantDevice(c.s.DeviceName, mac), len(c.s.Alarms), ui.apply, voiceIn)
	ui.ha = ha
	mic := newMicFeed(func() (micReader, error) { return audio.OpenMic() }, ha.server.VoiceAudio, lights, speaker.Sounding, speaker.AnnouncementLevel)
	if *micFile != "" {
		if mic.file, err = readWAV(*micFile); err != nil {
			log.Fatalf("-mic-file: %v", err)
		}
		log.Printf("voice: sending %s (%.1f s) in place of the microphones at the start of each run, for tests", *micFile, float64(len(mic.file))/audio.MicRate)
	}
	var wakeModels []wakeModel
	wakeStamp := "none"
	words := newWakeHelper(wakeHelperPath)
	go words.run()
	reloadWake := func() {
		if stamp := wakeFilesStamp(); stamp != wakeStamp {
			wakeStamp = stamp
			wakeModels = reloadWakeModels(words)
		}
	}
	mic.listener, mic.ungated = words.listen, *wakeUngated
	if *wakeFile != "" {
		if mic.live, err = readWAV(*wakeFile); err != nil {
			log.Fatalf("-wake-file: %v", err)
		}
		mic.livePos.Store(int64(len(mic.live)))
		log.Printf("voice: replacing the microphones with %s (%.1f s) at each SIGUSR2, for tests", *wakeFile, float64(len(mic.live))/audio.MicRate)
	}
	var voiceConfig esphome.VoiceConfig
	go mic.run()
	sat := newSatellite(ha.server, c.media, lights, mic)
	c.voice = sat
	c.alarmEvent = ha.alarm
	c.unlock = ui.login.unlock
	c.dismiss = ui.login.dismiss
	c.reset = func() {
		log.Printf("reset: clearing the Wi-Fi network, the settings and the alarms")
		if err := wifi.Clear(wifiConf); err != nil {
			log.Printf("reset: %v", err)
		}
		if c.ring != nil {
			c.stopRinging()
		}
		c.set, c.lightOn = nil, false
		c.s = settings.Defaults()
		c.save()
		logSettings(c.s)
		ui.login.reset()
		ha.unpair("reset")
		startSetup("reset")
	}

	keys := make(chan buttons.Event, 8)
	muted := false
	if keypad, err := openInput("gpio_keypad"); err != nil {
		log.Printf("buttons: %v", err)
	} else {
		ui.keypad = keypad
		if muted, err = buttons.IsDown(keypad, buttons.Mute); err != nil {
			log.Printf("buttons: %v", err)
		} else {
			ha.setMuted(muted)
		}
		go func() { log.Printf("buttons: %v", buttons.Read(keypad, keys)) }()
	}
	log.Printf("mute switch %s", onOff(muted))
	var presses buttons.Presses

	taps := make(chan time.Time, 1)
	if accel, err := openInput("accelerometer"); err != nil {
		log.Printf("accelerometer: %v", err)
	} else {
		device := "/sys/class/input/" + filepath.Base(accel.Name()) + "/device/"
		ui.accel = device
		if err := os.WriteFile(device+"enable", []byte("1"), 0); err != nil {
			log.Printf("accelerometer: %v", err)
		}
		go func() { log.Printf("accelerometer: %v", tap.Read(accel, taps)) }()
	}

	sensor, err := brightness.Sensor()
	if err != nil {
		log.Printf("light sensor: %v", err)
	}
	ui.sensor = sensor
	var dimmer brightness.Controller
	level := brightness.Curve[6].Brightness
	lux := 0.0

	resync := make(chan string, 1)
	synced := make(chan struct{})
	go timesync.Run(c.s.TimeServer, built, resync, synced)

	weatherInputs := make(chan weatherInput, 1)
	weatherResults := make(chan weatherResult)
	go pollWeather(weatherInputs, weatherResults)
	var sentInput weatherInput

	webService := mdns.Service{Type: "_http._tcp", Port: 80}
	services := func() []mdns.Service { return append([]mdns.Service{webService}, ha.services()...) }
	announced, announcedServices := c.s.DeviceName, services()
	responder := mdns.New("wlan0", announced, announcedServices...)
	responder.Debugf = debugf
	go responder.Run()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	talk := make(chan os.Signal, 1)
	signal.Notify(talk, syscall.SIGUSR1)
	replay := make(chan os.Signal, 1)
	signal.Notify(replay, syscall.SIGUSR2)

	var shown display.Frame
	var shownLevel display.Brightness
	var lightFailing, displayFailing bool
	var access developerAccess
	now := time.Now()
	valid := timeValid(now, built, trusted)
	log.Printf("time valid: %t", valid)
	if valid {
		c.checkedUntil = checkFrom(now, c.s.LastAlarm)
	}
	last, justSynced := now, false
	var lastSync time.Time
	publish := func() {
		w, a, _ := c.shownWeather(now)
		st := &status{Valid: valid, LastSync: lastSync, Lux: lux, Step: dimmer.Step(), Brightness: level,
			Muted: muted, NightLight: c.lightLevel, Setup: setup, Busy: c.busy(), Settings: c.s, Weather: w, Alerts: a,
			WeatherFeed: c.haWeather, AlertFeed: c.haAlerts}
		st.Settings.Alarms = slices.Clone(c.s.Alarms)
		if c.ring != nil {
			r := *c.ring
			st.Ring = &r
		}
		ui.status.Store(st)
	}
	publish()
	go ui.serve()
	for wakes, ticked := 0, true; ; {
		now = time.Now()
		if jump := now.Round(0).Sub(last.Round(0)) - now.Sub(last); jump.Abs() > 2*time.Second && !justSynced {
			log.Printf("system time jumped by %s, syncing", jump.Round(time.Millisecond))
			replace(resync, c.s.TimeServer)
		}
		last, justSynced = now, false
		if v := timeValid(now, built, trusted); v != valid {
			valid = v
			log.Printf("time valid: %t", valid)
		}

		everySecond := ticked && wakes%2 == 0
		ticked = false
		if everySecond && sensor != "" {
			var err error
			lux, err = brightness.ReadLux(sensor)
			logFailure(&lightFailing, "light sensor", err)
			if err == nil {
				b := dimmer.Update(lux, c.s.DisplayOffBelowLux, c.s.BrightnessOffset)
				debugf("light %.1f lux, step %d", lux, dimmer.Step())
				if b != level {
					log.Printf("brightness %s (light %.1f lux, step %d, offset %d)", b, lux, dimmer.Step(), c.s.BrightnessOffset)
					level = b
				}
				ha.setLight(now, lux)
			} else if level == display.Off {
				level = dimmer.Lit(c.s.BrightnessOffset)
			}
		}
		if everySecond {
			if stamp := fileStamp(settingsPath); stamp != settingsStamp {
				settingsStamp, c.saveAt = stamp, time.Time{}
				old := c.s
				c.s = loadSettings(c.s)
				if c.s.TimeServer != old.TimeServer {
					replace(resync, c.s.TimeServer)
				}
			}
		}
		if everySecond {
			reloadWake()
		}
		c.saveDue(now)
		access.apply(c.s.DeveloperAccess)
		if mac == "" {
			mac = wlanMAC()
		}
		ha.setDevice(homeAssistantDevice(c.s.DeviceName, mac))
		ha.setSynced(now, lastSync)
		ha.setRinging(c.ring != nil && !c.ring.snoozed())
		ha.setRingingAlarm(c.ringingSlot())
		ha.updateSignal(now, wifi.Signal)
		states, live := ha.states(c.s.WeatherEntity, c.s.AlertEntity)
		c.updateFeeds(states, live, now)
		_, shownAlerts, alertsOn := c.shownWeather(now)
		ha.setControls(c.s, c.lightOn, warningText(shownAlerts, alertsOn, now))
		pairing := ha.tick(now)
		if svc := services(); c.s.DeviceName != announced || !reflect.DeepEqual(svc, announcedServices) {
			announced, announcedServices = c.s.DeviceName, svc
			responder.Set(announced, svc...)
		}

		for _, p := range presses.Held(now) {
			debugf("press %s %s", p.Key, p.Kind)
			ha.press(p)
			c.press(p, now)
		}
		c.resetLeft, _ = presses.ResetLeft(now)
		c.tick(now, valid)
		sat.update(now, c.sounding(), muted)
		if vc := wakeConfig(wakeModels, c.s.WakeWords); !reflect.DeepEqual(vc, voiceConfig) {
			voiceConfig = vc
			ha.server.SetVoiceConfig(vc)
		}
		var wakeArgs []string
		if sat.subscribed {
			wakeArgs = helperArgs(wakeModels, c.s.WakeWords, c.s.WakeWordSensitivity)
		}
		words.set(wakeArgs)
		c.media.update(c.s.MediaVolume)
		ha.setMedia(c.media.state(), c.s.MediaVolume, c.media.muted)
		if in := (weatherInput{c.s.Location, c.s.Place, c.s.AlertsOn(), valid, c.haWeather.active(now), c.haAlerts.active(now)}); in != sentInput {
			logSources(in, sentInput, c.s)
			if in.location != sentInput.location {
				c.weather, c.alerts = weather.Current{}, weather.Alerts{}
			}
			replace(weatherInputs, in)
			sentInput = in
		}

		frame, bright := c.frame(now, valid, muted), level
		if bright == display.Off && c.lit(now) {
			bright = dimmer.Lit(c.s.BrightnessOffset)
		}
		code, showing := ui.login.showing(now, c.busy(), setup)
		if showing {
			bright = codeFrame(&frame, code)
		} else if pairing && !c.busy() {
			bright = codeFrame(&frame, pairText)
		}
		c.updateNightLight(now, valid, showing)
		if frame != shown || bright != shownLevel || everySecond {
			logFailure(&displayFailing, "display", disp.Show(frame, bright))
			debugf("display % x / % x, control %02x", frame[0], frame[1], bright.ControlByte())
			shown, shownLevel = frame, bright
		}

		publish()
		halfSecond := 500 * time.Millisecond
		wake := time.NewTimer(halfSecond - time.Duration(now.Nanosecond())%halfSecond)
		select {
		case <-wake.C:
			wakes++
			ticked = true
		case ev := <-keys:
			debugf("key %s down=%t", ev.Key, ev.Down)
			c.wakeUntil = ev.Received.Add(wakeTime)
			if ev.Key == buttons.Mute {
				muted = ev.Down
				log.Printf("mute switch %s", onOff(muted))
				ha.setMuted(muted)
			}
			for _, p := range presses.Event(ev) {
				debugf("press %s %s", p.Key, p.Kind)
				ha.press(p)
				c.press(p, ev.Received)
			}
		case t := <-taps:
			log.Printf("tap")
			c.wakeUntil = t.Add(wakeTime)
			ha.tap()
			c.tap(t)
		case e := <-c.media.ended:
			c.media.end(e)
		case m := <-voiceIn:
			if w, ok := m.(esphome.VoiceWakeWords); ok {
				log.Printf("home assistant: wake words %q", w.Active)
				c.change(request{homeAssistant: true, change: func(s settings.Settings) (settings.Settings, []string) {
					s.WakeWords = append([]string{}, w.Active...)
					return s, nil
				}}, time.Now())
				reloadWake()
				voiceConfig = wakeConfig(wakeModels, c.s.WakeWords)
				ha.server.SetVoiceConfig(voiceConfig)
				close(w.Done)
				break
			}
			sat.message(m, time.Now())
		case d := <-words.detections:
			now := time.Now()
			m, active := heard(wakeModels, c.s.WakeWords, d.ID)
			why := wakeBlocked(sat, c.ring != nil && !c.ring.snoozed(), muted, mic.echoFree(now), mic.ready())
			if !active {
				why = "not an active wake word"
			}
			if why != "" {
				log.Printf("wake word: %s heard (%.2f), ignored: %s", d.ID, d.Probability, why)
				break
			}
			log.Printf("wake word: %s heard (%.2f)", d.ID, d.Probability)
			sat.start(m.Phrase, now)
			if clip := wakeSounds[c.s.WakeSound]; sat.busy() && clip != nil {
				c.player.Play(audio.Sound{Clip: clip, Gain: wakeGain(c.s.MediaVolume)})
			}
		case <-replay:
			log.Printf("voice: SIGUSR2, replacing the microphones with the -wake-file")
			mic.replay()
		case <-talk:
			log.Printf("voice: SIGUSR1, starting a conversation")
			sat.start("", time.Now())
		case r := <-weatherResults:
			c.weatherResult(r)
		case <-setupDone:
			setup = false
			if !wifi.Configured(wifiConf) {
				startSetup("no Wi-Fi network configured")
			}
		case <-synced:
			trusted, justSynced, lastSync = true, true, time.Now()
		case r := <-ui.requests:
			var problems []string
			if r.change != nil || r.nightLight != nil || r.media != nil {
				server := c.s.TimeServer
				problems = c.change(r, time.Now())
				if c.s.TimeServer != server {
					replace(resync, c.s.TimeServer)
				}
			} else if r.startSetup {
				startSetup("Wi-Fi network changed")
			} else if err := setClock(r.setTime, valid, built); err != nil {
				problems = []string{err.Error()}
			} else {
				trusted, justSynced = true, true
				valid = timeValid(time.Now(), built, trusted)
				log.Printf("time set from a browser to %s; time valid: %t", time.Now().UTC().Format(time.RFC3339), valid)
			}
			publish()
			r.done <- problems
		case sig := <-stop:
			log.Printf("%s, clearing the display, switching off the night light, the status LEDs and the amplifier", sig)
			if !c.saveAt.IsZero() {
				c.save()
			}
			disp.Show(display.Frame{}, display.Off)
			disp.Close()
			os.WriteFile(nightLightPath, []byte("0"), 0)
			words.close()
			mic.close()
			c.player.Close()
			lights.Close()
			responder.Close()
			if setup {
				if err := wifi.Hotspot(false); err != nil {
					log.Printf("setup hotspot: %v", err)
				}
			}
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

// replace sends v, replacing a value that the receiver has not picked up yet.
func replace[T any](ch chan T, v T) {
	select {
	case <-ch:
	default:
	}
	ch <- v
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
	logSettings(s)
	return s
}

func logSettings(s settings.Settings) {
	log.Printf("settings: time_format %s, time_zone %q (%s), time_server %q, brightness_offset %d, display_off_below_lux %g",
		s.TimeFormat, s.TimeZone, s.Zone, s.TimeServer, s.BrightnessOffset, s.DisplayOffBelowLux)
	log.Printf("settings: volume %d, media_volume %d, snooze_minutes %d, ring_timeout_minutes %d, night_light_level %d, wake_light %t, wake_light_minutes %d",
		s.Volume, s.MediaVolume, s.SnoozeMinutes, s.RingTimeoutMinutes, s.NightLightLevel, s.WakeLight, s.WakeLightMinutes)
	log.Printf("settings: location %q (%s), temperature_unit %s, weather_alerts %s, developer_access %t, device_name %s, weather_entity %q, alert_entity %q",
		s.Location, s.Place.Name, s.TemperatureUnit, s.WeatherAlerts, s.DeveloperAccess, s.DeviceName, s.WeatherEntity, s.AlertEntity)
	for i, a := range s.Alarms {
		log.Printf("settings: alarm %d %s", i+1, describe(a))
	}
}

// setClock sets the system time from a browser, only while the time is not
// valid, so that a browser with a wrong clock cannot change a synced time.
func setClock(t time.Time, valid bool, built time.Time) error {
	if valid {
		return errors.New("the clock already has a valid time")
	}
	if latest := built.AddDate(10, 0, 0); t.Before(built) || t.After(latest) {
		return fmt.Errorf("the browser's time %s is not between clockd's build date and 10 years after it", t.UTC().Format(time.RFC3339))
	}
	tv := syscall.NsecToTimeval(t.UnixNano())
	return syscall.Settimeofday(&tv)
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
