package settings

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLoadWritesDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s, problems, err := Load(path)
	if err != nil || len(problems) > 0 || !reflect.DeepEqual(s, Defaults()) {
		t.Fatalf("%+v %v %v", s, problems, err)
	}
	again, _, err := Load(path)
	if err != nil || !reflect.DeepEqual(again, Defaults()) {
		t.Errorf("reading the written defaults gave %+v %v", again, err)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("%d files left in the directory", len(entries))
	}
}

func TestParse(t *testing.T) {
	s, problems, err := parse([]byte(`{"time_format": "12h", "time_zone": "Europe/Amsterdam", "volume": 3, "developer_access": true}`))
	if err != nil || len(problems) > 0 || s.TimeFormat != "12h" || s.Zone.String() != "Europe/Amsterdam" || s.Volume != 3 || !s.DeveloperAccess {
		t.Errorf("%+v %v %v", s, problems, err)
	}
	if s, _, _ := parse([]byte(`{}`)); s.DeveloperAccess {
		t.Error("developer_access is on by default")
	}

	s, problems, _ = parse([]byte(`{"time_format": "13h", "time_zone": "Mars/Base", "brightness_offset": 12, "display_off_below_lux": -1,
		"volume": 0, "media_volume": 11, "snooze_minutes": 0, "ring_timeout_minutes": 0, "night_light_level": 256, "wake_light_minutes": 0, "alarms": []}`))
	if len(problems) != 11 || !reflect.DeepEqual(s, Defaults()) {
		t.Errorf("%+v %v", s, problems)
	}

	if s, problems, _ := parse([]byte(`{"display_off_below_lux": 50.5}`)); len(problems) != 1 || s.DisplayOffBelowLux != 0.5 {
		t.Errorf("display_off_below_lux above 50: %g %v", s.DisplayOffBelowLux, problems)
	}

	for _, broken := range []string{`{"time_format": `, `{"brightness_offset": "1"}`,
		`{"alarms": [{"time": "24:00"}]}`, `{"alarms": [{"repeat": "mon,funday"}]}`} {
		if _, _, err := parse([]byte(broken)); err == nil {
			t.Errorf("%s accepted", broken)
		}
	}
}

func TestWakeWordSettings(t *testing.T) {
	s, problems, _ := parse([]byte(`{"wake_words": ["hey_jarvis", "okay_nabu"], "wake_word_sensitivity": "very sensitive", "wake_sound": "off"}`))
	if len(problems) != 0 || !reflect.DeepEqual(s.WakeWords, []string{"hey_jarvis", "okay_nabu"}) || s.WakeWordSensitivity != "very sensitive" || s.WakeSound != "off" {
		t.Errorf("%q %q %q %v", s.WakeWords, s.WakeWordSensitivity, s.WakeSound, problems)
	}
	for _, none := range []string{`{"wake_words": []}`, `{"wake_words": null}`} {
		if s, _, _ := parse([]byte(none)); s.WakeWords == nil || len(s.WakeWords) != 0 {
			t.Errorf("%s: %q", none, s.WakeWords)
		}
	}
	s, problems, _ = parse([]byte(`{"wake_words": ["a", "b", "c"], "wake_word_sensitivity": "loud", "wake_sound": "horn"}`))
	d := Defaults()
	if len(problems) != 3 || !reflect.DeepEqual(s.WakeWords, d.WakeWords) || s.WakeWordSensitivity != d.WakeWordSensitivity || s.WakeSound != d.WakeSound {
		t.Errorf("%q %q %q %v", s.WakeWords, s.WakeWordSensitivity, s.WakeSound, problems)
	}
	for _, bad := range []string{`{"wake_words": ["okay_nabu", "okay_nabu"]}`, `{"wake_words": [""]}`} {
		if s, problems, _ := parse([]byte(bad)); len(problems) != 1 || !reflect.DeepEqual(s.WakeWords, d.WakeWords) {
			t.Errorf("%s: %q %v", bad, s.WakeWords, problems)
		}
	}
	if _, problems := Apply(d, map[string]string{"wake_words": "hey_jarvis"}); len(problems) != 1 {
		t.Errorf("wake_words changed as text: %v", problems)
	}
	if s, problems := Apply(d, map[string]string{"wake_sound": "rising"}); problems != nil || s.WakeSound != "rising" {
		t.Errorf("wake_sound: %v", problems)
	}
}

func TestAlarms(t *testing.T) {
	s, _, err := parse([]byte(`{"alarms": [
		{"time": "06:45", "repeat": "weekdays", "enabled": true},
		{"time": "9:05", "repeat": "sat,mon", "silent": true},
		{"repeat": "daily"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	want := []Alarm{{6*60 + 45, Weekdays, true, false}, {9*60 + 5, 1<<time.Saturday | 1<<time.Monday, false, true}, {7 * 60, Daily, false, false}}
	if !reflect.DeepEqual(s.Alarms, want) {
		t.Errorf("%+v, want %+v", s.Alarms, want)
	}

	path := filepath.Join(t.TempDir(), "settings.json")
	s.LastAlarm = time.Date(2026, 12, 2, 6, 45, 0, 0, time.UTC)
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	again, _, err := Load(path)
	if err != nil || !reflect.DeepEqual(again.Alarms, want) || !again.LastAlarm.Equal(s.LastAlarm) {
		t.Errorf("saved and loaded: %+v %v %v", again.Alarms, again.LastAlarm, err)
	}
	data, _ := os.ReadFile(path)
	for _, text := range []string{`"time": "09:05"`, `"repeat": "mon,sat"`, `"repeat": "weekdays"`, `"silent": true`, `"developer_access": false`} {
		if !strings.Contains(string(data), text) {
			t.Errorf("saved file lacks %s", text)
		}
	}
}

func TestApply(t *testing.T) {
	s := Defaults()
	s.LastAlarm = time.Date(2026, 12, 2, 6, 45, 0, 0, time.UTC)
	values := Values(s)
	if values["volume"] != "5" || values["wake_light"] != "false" || values["time_zone"] != "" || values["last_alarm"] != "" || values["developer_access"] != "false" {
		t.Fatalf("%v", values)
	}
	values["time_zone"], values["volume"], values["display_off_below_lux"], values["wake_light"], values["developer_access"] = " Europe/Amsterdam ", "3", "1.5", "on", "on"
	changed, problems := Apply(s, values)
	if problems != nil || changed.Zone.String() != "Europe/Amsterdam" || changed.Volume != 3 || changed.DisplayOffBelowLux != 1.5 ||
		!changed.WakeLight || !changed.DeveloperAccess || !changed.LastAlarm.Equal(s.LastAlarm) || len(changed.Alarms) != 3 {
		t.Errorf("%+v %v", changed, problems)
	}
	if changed, _ := Apply(changed, map[string]string{"developer_access": "false"}); changed.DeveloperAccess {
		t.Error("developer_access stayed on")
	}

	for want, values := range map[string]map[string]string{
		"volume 11 is outside 1 to 10":                                               {"volume": "11"},
		"media_volume 0 is outside 1 to 10":                                          {"media_volume": "0"},
		`volume "loud" is not a number`:                                              {"volume": "loud"},
		"volume must be a whole number":                                              {"volume": "2.5"},
		"time_zone: unknown time zone Europe/Amsterdan":                              {"time_zone": "Europe/Amsterdan"},
		`time_server "http://pool" is not a host name or address`:                    {"time_server": "http://pool"},
		`display_off_below_lux "NaN" is not a number`:                                {"display_off_below_lux": "NaN"},
		`display_off_below_lux "inf" is not a number`:                                {"display_off_below_lux": "inf"},
		"alarms is not a setting":                                                    {"alarms": "07:00"},
		"time_format \"13h\" is not \"24h\" or \"12h\"\nvolume 0 is outside 1 to 10": {"time_format": "13h", "volume": "0"},
	} {
		unchanged, problems := Apply(s, values)
		if got := strings.Join(problems, "\n"); got != want || unchanged.Volume != 5 {
			t.Errorf("%v: %s, want %s", values, got, want)
		}
	}
}

func TestValidHost(t *testing.T) {
	for host, want := range map[string]bool{"": true, "pool.ntp.org": true, "router": true, "192.168.0.1": true, "fe80::1": true,
		"ntp server": false, "http://pool.ntp.org": false, "pool..org": false, "pool.ntp.org:123": false} {
		if validHost(host) != want {
			t.Errorf("validHost(%q) = %t", host, !want)
		}
	}
}

func TestPlace(t *testing.T) {
	s, problems, _ := parse([]byte(`{"location": "Utrecht", "location_place": "Utrecht, The Netherlands", "location_country": "NL",
		"location_time_zone": "Europe/Amsterdam", "temperature_unit": "F"}`))
	if problems != nil || s.Zone.String() != "Europe/Amsterdam" || !s.AlertsOn() || s.TemperatureUnit != "F" {
		t.Errorf("%+v %v", s, problems)
	}
	s.SetPlace(Place{Name: "Graz, Austria", Country: "AT", TimeZone: "Europe/Vienna"})
	if s.Zone.String() != "Europe/Vienna" || s.AlertsOn() {
		t.Errorf("%+v", s)
	}
	s.WeatherAlerts = "on"
	if !s.AlertsOn() {
		t.Error("alerts switched on stay off")
	}
	s.SetPlace(Place{})
	if s.Zone != time.Local {
		t.Errorf("zone %s without a place", s.Zone)
	}

	s, _, _ = parse([]byte(`{"time_zone": "Europe/London", "location_time_zone": "Europe/Amsterdam"}`))
	if s.Zone.String() != "Europe/London" {
		t.Errorf("zone %s, want the one set by hand", s.Zone)
	}

	s, problems, _ = parse([]byte(`{"location_time_zone": "Mars/Base", "temperature_unit": "K", "weather_alerts": "yes"}`))
	if len(problems) != 3 || s.Zone != time.Local || s.TemperatureUnit != "C" || s.WeatherAlerts != "auto" {
		t.Errorf("%+v %v", s, problems)
	}
}

func TestDeviceName(t *testing.T) {
	for name, want := range map[string]bool{"luna": true, "a": true, "clock-2": true, "0": true, strings.Repeat("a", 31): true,
		"": false, strings.Repeat("a", 32): false, "Luna": false, "-luna": false, "luna-": false, "-": false,
		"my clock": false, "luna.local": false, "luna_2": false, "kloké": false} {
		if validDeviceName(name) != want {
			t.Errorf("validDeviceName(%q) = %t", name, !want)
		}
	}
	if s, problems, _ := parse([]byte(`{}`)); s.DeviceName != "luna" || problems != nil {
		t.Errorf("default %q %v", s.DeviceName, problems)
	}
	if s, problems, _ := parse([]byte(`{"device_name": "Bed Room"}`)); s.DeviceName != "luna" || len(problems) != 1 {
		t.Errorf("an invalid name in the file: %q %v", s.DeviceName, problems)
	}
	if s, problems := Apply(Defaults(), map[string]string{"device_name": " bedroom "}); s.DeviceName != "bedroom" || problems != nil {
		t.Errorf("%q %v", s.DeviceName, problems)
	}
	want := `device_name "bed room" is not 1 to 31 lowercase letters, digits or hyphens, without a hyphen at the start or the end`
	if s, problems := Apply(Defaults(), map[string]string{"device_name": "bed room"}); s.DeviceName != "luna" || strings.Join(problems, "\n") != want {
		t.Errorf("%q %v", s.DeviceName, problems)
	}
}

func TestEntities(t *testing.T) {
	s, problems := Apply(Defaults(), map[string]string{"weather_entity": "weather.forecast_home", "alert_entity": "binary_sensor.storm_2"})
	if problems != nil || s.WeatherEntity != "weather.forecast_home" || s.AlertEntity != "binary_sensor.storm_2" {
		t.Fatalf("%v %q %q", problems, s.WeatherEntity, s.AlertEntity)
	}
	if s, problems := Apply(s, map[string]string{"weather_entity": "", "alert_entity": ""}); problems != nil || s.WeatherEntity != "" || s.AlertEntity != "" {
		t.Errorf("clearing: %v", problems)
	}
	for _, values := range []map[string]string{
		{"weather_entity": "sensor.temperature"},
		{"weather_entity": "weather"},
		{"weather_entity": "Weather.Home"},
		{"alert_entity": "binary_sensor.storm warning"},
		{"alert_entity": "binary_sensor."},
		{"alert_entity": ".storm"},
		{"alert_entity": "a.b.c"},
		{"alert_entity": "_sensor.storm"},
		{"alert_entity": "sensor.storm_"},
		{"alert_entity": "sensor.<script>"},
		{"alert_entity": "sensor." + strings.Repeat("a", 249)},
		{"alert_entity": "sensor.luna_weather_warning"},
		{"device_name": "my-clock", "alert_entity": "sensor.my_clock_weather_warning"},
	} {
		if unchanged, problems := Apply(Defaults(), values); len(problems) != 1 || unchanged.WeatherEntity != "" || unchanged.AlertEntity != "" {
			t.Errorf("%v: %v", values, problems)
		}
	}
	if _, problems := Apply(Defaults(), map[string]string{"alert_entity": "sensor." + strings.Repeat("a", 248)}); problems != nil {
		t.Errorf("255 characters: %v", problems)
	}
	s, _ = Apply(Defaults(), map[string]string{"alert_entity": "sensor.kitchen_weather_warning"})
	if _, problems := Apply(s, map[string]string{"device_name": "kitchen"}); len(problems) != 1 {
		t.Errorf("renaming the clock after its alert entity: %v", problems)
	}
	if s, problems, _ := parse([]byte(`{"weather_entity": "sensor.x", "alert_entity": "sensor.luna_weather_warning"}`)); s.WeatherEntity != "" || s.AlertEntity != "" || len(problems) != 2 {
		t.Errorf("file: %q %q %v", s.WeatherEntity, s.AlertEntity, problems)
	}
}
