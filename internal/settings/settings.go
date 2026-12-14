// Package settings reads and writes /data/cfw/settings.json.
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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
	MediaVolume        int       `json:"media_volume"`
	SnoozeMinutes      int       `json:"snooze_minutes"`
	RingTimeoutMinutes int       `json:"ring_timeout_minutes"`
	NightLightLevel    int       `json:"night_light_level"`
	WakeLight          bool      `json:"wake_light"`
	WakeLightMinutes   int       `json:"wake_light_minutes"`
	Alarms             []Alarm   `json:"alarms"`
	LastAlarm          time.Time `json:"last_alarm,omitzero"`
	Location           string    `json:"location"`
	Place
	TemperatureUnit string `json:"temperature_unit"`
	WeatherAlerts   string `json:"weather_alerts"`
	DeveloperAccess bool   `json:"developer_access"`
	DeviceName      string `json:"device_name"`
	WeatherEntity   string `json:"weather_entity"`
	AlertEntity     string `json:"alert_entity"`
	// WakeWords are the ids of the active wake words, in the order of Home
	// Assistant's wake word selects.
	WakeWords           []string `json:"wake_words"`
	WakeWordSensitivity string   `json:"wake_word_sensitivity"`
	WakeSound           string   `json:"wake_sound"`
	// Zone is loaded from TimeZone, else from the place, else the system zone.
	Zone *time.Location `json:"-"`
}

// Place is the location resolved by geocoding from Query, written by clockd.
type Place struct {
	Query     string  `json:"location_query"`
	Name      string  `json:"location_place"`
	Latitude  float64 `json:"location_latitude"`
	Longitude float64 `json:"location_longitude"`
	Country   string  `json:"location_country"`
	TimeZone  string  `json:"location_time_zone"`
}

func Defaults() Settings {
	return Settings{
		TimeFormat:          "24h",
		DisplayOffBelowLux:  0.5,
		Volume:              5,
		MediaVolume:         5,
		SnoozeMinutes:       9,
		RingTimeoutMinutes:  15,
		NightLightLevel:     64,
		WakeLightMinutes:    15,
		Alarms:              []Alarm{defaultAlarm, defaultAlarm, defaultAlarm},
		TemperatureUnit:     "C",
		WeatherAlerts:       "auto",
		DeviceName:          "luna",
		WakeWords:           []string{"okay_nabu"},
		WakeWordSensitivity: "slightly sensitive",
		WakeSound:           "rising",
		Zone:                time.Local,
	}
}

var defaultAlarm = Alarm{Time: 7 * 60}

// The limits that Home Assistant's controls share with the file and the web UI.
const (
	MinBrightnessOffset   = -9
	MaxBrightnessOffset   = 9
	MaxDisplayOffBelowLux = 50
	MinVolume             = 1
	MaxVolume             = 10
	MaxNightLightLevel    = 255
)

var (
	TimeFormats      = []string{"24h", "12h"}
	TemperatureUnits = []string{"C", "F"}
	WeatherAlerts    = []string{"auto", "on", "off"}
	// Sensitivities are named as on the Home Assistant Voice PE.
	Sensitivities = []string{"slightly sensitive", "moderately sensitive", "very sensitive"}
	WakeSounds    = []string{"soft", "rising", "low", "off"}
)

// MaxWakeWords is how many wake words can be active at once: Home
// Assistant has two wake word selects per device.
const MaxWakeWords = 2

// SetPlace stores the resolved location. Its time zone applies while time_zone
// is empty.
func (s *Settings) SetPlace(p Place) {
	s.Place = p
	if s.TimeZone == "" {
		s.Zone = time.Local
		if loc, err := time.LoadLocation(p.TimeZone); err == nil && p.TimeZone != "" {
			s.Zone = loc
		}
	}
}

// AlertsOn: "auto" shows weather alerts for places in the Netherlands only.
func (s Settings) AlertsOn() bool {
	return s.WeatherAlerts == "on" || s.WeatherAlerts == "auto" && s.Country == "NL"
}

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
	return WriteFile(path, append(data, '\n'))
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
	if check(!slices.Contains(TimeFormats, s.TimeFormat), "time_format %q is not \"24h\" or \"12h\"", s.TimeFormat) {
		s.TimeFormat = d.TimeFormat
	}
	if s.TimeZone != "" {
		loc, err := time.LoadLocation(s.TimeZone)
		if check(err != nil, "time_zone: %v", err) {
			s.TimeZone, loc = "", time.Local
		}
		s.Zone = loc
	}
	if s.Place.TimeZone != "" {
		_, err := time.LoadLocation(s.Place.TimeZone)
		if check(err != nil, "location_time_zone: %v", err) {
			s.Place.TimeZone = ""
		}
	}
	if s.Location == "" {
		s.Place = Place{}
	}
	s.SetPlace(s.Place)
	if check(!slices.Contains(TemperatureUnits, s.TemperatureUnit), "temperature_unit %q is not \"C\" or \"F\"", s.TemperatureUnit) {
		s.TemperatureUnit = d.TemperatureUnit
	}
	if check(!slices.Contains(WeatherAlerts, s.WeatherAlerts), "weather_alerts %q is not \"auto\", \"on\" or \"off\"", s.WeatherAlerts) {
		s.WeatherAlerts = d.WeatherAlerts
	}
	if check(!validHost(s.TimeServer), "time_server %q is not a host name or address", s.TimeServer) {
		s.TimeServer = d.TimeServer
	}
	if check(s.BrightnessOffset < MinBrightnessOffset || s.BrightnessOffset > MaxBrightnessOffset, "brightness_offset %d is outside %d to %d", s.BrightnessOffset, MinBrightnessOffset, MaxBrightnessOffset) {
		s.BrightnessOffset = d.BrightnessOffset
	}
	if check(s.DisplayOffBelowLux < 0 || s.DisplayOffBelowLux > MaxDisplayOffBelowLux, "display_off_below_lux %g is outside 0 to %d", s.DisplayOffBelowLux, MaxDisplayOffBelowLux) {
		s.DisplayOffBelowLux = d.DisplayOffBelowLux
	}
	if check(s.Volume < MinVolume || s.Volume > MaxVolume, "volume %d is outside %d to %d", s.Volume, MinVolume, MaxVolume) {
		s.Volume = d.Volume
	}
	if check(s.MediaVolume < MinVolume || s.MediaVolume > MaxVolume, "media_volume %d is outside %d to %d", s.MediaVolume, MinVolume, MaxVolume) {
		s.MediaVolume = d.MediaVolume
	}
	if check(s.SnoozeMinutes < 1 || s.SnoozeMinutes > 60, "snooze_minutes %d is outside 1 to 60", s.SnoozeMinutes) {
		s.SnoozeMinutes = d.SnoozeMinutes
	}
	if check(s.RingTimeoutMinutes < 1 || s.RingTimeoutMinutes > 120, "ring_timeout_minutes %d is outside 1 to 120", s.RingTimeoutMinutes) {
		s.RingTimeoutMinutes = d.RingTimeoutMinutes
	}
	if check(s.NightLightLevel < 1 || s.NightLightLevel > MaxNightLightLevel, "night_light_level %d is outside 1 to %d", s.NightLightLevel, MaxNightLightLevel) {
		s.NightLightLevel = d.NightLightLevel
	}
	if check(s.WakeLightMinutes < 1 || s.WakeLightMinutes > 120, "wake_light_minutes %d is outside 1 to 120", s.WakeLightMinutes) {
		s.WakeLightMinutes = d.WakeLightMinutes
	}
	if check(!validDeviceName(s.DeviceName), "device_name %q is not 1 to 31 lowercase letters, digits or hyphens, without a hyphen at the start or the end", s.DeviceName) {
		s.DeviceName = d.DeviceName
	}
	if check(!validEntityID(s.WeatherEntity) || s.WeatherEntity != "" && !strings.HasPrefix(s.WeatherEntity, "weather."),
		"weather_entity %q is not the id of a weather entity, such as weather.home", s.WeatherEntity) {
		s.WeatherEntity = d.WeatherEntity
	}
	if check(!validEntityID(s.AlertEntity), "alert_entity %q is not an entity id such as binary_sensor.storm_warning", s.AlertEntity) {
		s.AlertEntity = d.AlertEntity
	}
	if check(s.AlertEntity != "" && s.AlertEntity == OwnWarningEntity(s.DeviceName), "alert_entity %q is this clock's own Weather warning", s.AlertEntity) {
		s.AlertEntity = d.AlertEntity
	}
	if check(!slices.Contains(Sensitivities, s.WakeWordSensitivity), "wake_word_sensitivity %q is not one of %q", s.WakeWordSensitivity, Sensitivities) {
		s.WakeWordSensitivity = d.WakeWordSensitivity
	}
	if check(!slices.Contains(WakeSounds, s.WakeSound), "wake_sound %q is not one of %q", s.WakeSound, WakeSounds) {
		s.WakeSound = d.WakeSound
	}
	if s.WakeWords == nil {
		s.WakeWords = []string{}
	}
	if check(len(s.WakeWords) > MaxWakeWords || slices.Contains(s.WakeWords, "") || len(s.WakeWords) == 2 && s.WakeWords[0] == s.WakeWords[1],
		"wake_words has more than %d entries, an empty one or one twice", MaxWakeWords) {
		s.WakeWords = d.WakeWords
	}
	if check(len(s.Alarms) == 0, "alarms is empty, slot 1 is the button alarm") {
		s.Alarms = d.Alarms
	}
	return s, problems, nil
}

func validHost(h string) bool {
	if h == "" || net.ParseIP(h) != nil {
		return true
	}
	for label := range strings.SplitSeq(h, ".") {
		if label == "" || strings.Trim(label, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-") != "" {
			return false
		}
	}
	return len(h) <= 253
}

// validDeviceName follows the ESPHome rules for a device name, which is
// also the host name in <name>.local.
func validDeviceName(name string) bool {
	return name != "" && len(name) <= 31 && strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789-") == "" &&
		name[0] != '-' && name[len(name)-1] != '-'
}

// validEntityID takes a Home Assistant entity id, domain.object_id, of
// lowercase letters, digits and underscores, not starting or ending with an
// underscore, or nothing.
func validEntityID(id string) bool {
	domain, object, found := strings.Cut(id, ".")
	valid := func(part string) bool {
		return part != "" && strings.Trim(part, "abcdefghijklmnopqrstuvwxyz0123456789_") == "" &&
			part[0] != '_' && part[len(part)-1] != '_'
	}
	return id == "" || found && valid(domain) && valid(object) && len(id) <= 255
}

// OwnWarningEntity is the id Home Assistant gives the clock's Weather
// warning sensor.
func OwnWarningEntity(deviceName string) string {
	return "sensor." + strings.ReplaceAll(deviceName, "-", "_") + "_weather_warning"
}

// Values gives the settings other than the alarms as text, keyed like the file.
func Values(s Settings) map[string]string {
	values := map[string]string{}
	for k, v := range toMap(s) {
		switch v.(type) {
		case string, float64, bool:
			values[k] = fmt.Sprint(v)
		}
	}
	delete(values, "last_alarm")
	return values
}

// Apply changes the settings named in values, as Values gives them. Unlike
// Load it rejects the change when any value is invalid, and lists why.
func Apply(s Settings, values map[string]string) (Settings, []string) {
	m := toMap(s)
	var problems []string
	for _, k := range slices.Sorted(maps.Keys(values)) {
		v := strings.TrimSpace(values[k])
		switch m[k].(type) {
		case string:
			m[k] = v
		case bool:
			m[k] = v == "true" || v == "on"
		case float64:
			n, err := strconv.ParseFloat(v, 64)
			if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
				problems = append(problems, fmt.Sprintf("%s %q is not a number", k, v))
			}
			m[k] = n
		default:
			problems = append(problems, k+" is not a setting")
		}
	}
	if problems != nil {
		return s, problems
	}
	data, err := json.Marshal(m)
	if err != nil {
		return s, []string{err.Error()}
	}
	changed, problems, err := parse(data)
	if typeErr, ok := err.(*json.UnmarshalTypeError); ok {
		return s, []string{typeErr.Field + " must be a whole number"}
	}
	if err != nil {
		return s, []string{err.Error()}
	}
	if problems != nil {
		return s, problems
	}
	return changed, nil
}

func toMap(s Settings) map[string]any {
	data, _ := json.Marshal(s)
	var m map[string]any
	json.Unmarshal(data, &m)
	return m
}

// WriteFile replaces path atomically: it writes and syncs a temporary file in
// the same directory, renames it over path and syncs the directory.
func WriteFile(path string, data []byte) error {
	return WriteFileMode(path, data, 0o644)
}

// WriteFileMode is WriteFile with the file's permissions.
func WriteFileMode(path string, data []byte, mode os.FileMode) error {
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
		err = os.Chmod(tmp.Name(), mode)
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
