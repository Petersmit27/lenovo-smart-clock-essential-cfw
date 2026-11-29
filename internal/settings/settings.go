// Package settings reads and writes /data/cfw/settings.json.
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
	_ "time/tzdata"
)

type Settings struct {
	TimeFormat         string    `json:"time_format"`
	TimeZone           string    `json:"time_zone"`
	TimeServer         string    `json:"time_server"`
	BrightnessOffset   int       `json:"brightness_offset"`
	DisplayOffBelowLux float64   `json:"display_off_below_lux"`
	Volume             int       `json:"volume"`
	SnoozeMinutes      int       `json:"snooze_minutes"`
	RingTimeoutMinutes int       `json:"ring_timeout_minutes"`
	NightLightLevel    int       `json:"night_light_level"`
	WakeLight          bool      `json:"wake_light"`
	WakeLightMinutes   int       `json:"wake_light_minutes"`
	Alarms             []Alarm   `json:"alarms"`
	LastAlarm          time.Time `json:"last_alarm,omitzero"`
	// Location is loaded once from TimeZone; the system zone when it is empty.
	Location *time.Location `json:"-"`
}

func Defaults() Settings {
	return Settings{
		TimeFormat:         "24h",
		Volume:             5,
		SnoozeMinutes:      9,
		RingTimeoutMinutes: 15,
		NightLightLevel:    64,
		WakeLightMinutes:   15,
		Alarms:             []Alarm{defaultAlarm, defaultAlarm, defaultAlarm},
		Location:           time.Local,
	}
}

var defaultAlarm = Alarm{Time: 7 * 60}

// Load writes the defaults when the file does not exist, so that every key is
// there to edit. Keys missing from the file keep their default, and invalid
// values are replaced by the default and reported in problems.
// A value of the wrong JSON type, or an alarm that cannot be read, rejects
// the whole file.
func Load(path string) (s Settings, problems []string, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		err = Save(path, Defaults())
		data, _ = os.ReadFile(path)
	}
	if err != nil {
		return Defaults(), nil, err
	}
	return parse(data)
}

func Save(path string, s Settings) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(path, append(data, '\n'))
}

func parse(data []byte) (Settings, []string, error) {
	s := Defaults()
	if err := json.Unmarshal(data, &s); err != nil {
		return Defaults(), nil, err
	}
	d := Defaults()
	var problems []string
	check := func(bad bool, format string, args ...any) bool {
		if bad {
			problems = append(problems, fmt.Sprintf(format, args...))
		}
		return bad
	}
	if check(s.TimeFormat != "24h" && s.TimeFormat != "12h", "time_format %q is not \"24h\" or \"12h\"", s.TimeFormat) {
		s.TimeFormat = d.TimeFormat
	}
	if s.TimeZone != "" {
		loc, err := time.LoadLocation(s.TimeZone)
		if check(err != nil, "time_zone: %v", err) {
			s.TimeZone, loc = "", time.Local
		}
		s.Location = loc
	}
	if check(s.BrightnessOffset < -9 || s.BrightnessOffset > 9, "brightness_offset %d is outside -9 to 9", s.BrightnessOffset) {
		s.BrightnessOffset = d.BrightnessOffset
	}
	if check(s.DisplayOffBelowLux < 0, "display_off_below_lux %g is negative", s.DisplayOffBelowLux) {
		s.DisplayOffBelowLux = d.DisplayOffBelowLux
	}
	if check(s.Volume < 1 || s.Volume > 10, "volume %d is outside 1 to 10", s.Volume) {
		s.Volume = d.Volume
	}
	if check(s.SnoozeMinutes < 1 || s.SnoozeMinutes > 60, "snooze_minutes %d is outside 1 to 60", s.SnoozeMinutes) {
		s.SnoozeMinutes = d.SnoozeMinutes
	}
	if check(s.RingTimeoutMinutes < 1 || s.RingTimeoutMinutes > 120, "ring_timeout_minutes %d is outside 1 to 120", s.RingTimeoutMinutes) {
		s.RingTimeoutMinutes = d.RingTimeoutMinutes
	}
	if check(s.NightLightLevel < 1 || s.NightLightLevel > 255, "night_light_level %d is outside 1 to 255", s.NightLightLevel) {
		s.NightLightLevel = d.NightLightLevel
	}
	if check(s.WakeLightMinutes < 1 || s.WakeLightMinutes > 120, "wake_light_minutes %d is outside 1 to 120", s.WakeLightMinutes) {
		s.WakeLightMinutes = d.WakeLightMinutes
	}
	if check(len(s.Alarms) == 0, "alarms is empty, slot 1 is the button alarm") {
		s.Alarms = d.Alarms
	}
	return s, problems, nil
}

// writeFile replaces path atomically: it writes and syncs a temporary file in
// the same directory, renames it over path and syncs the directory.
func writeFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
