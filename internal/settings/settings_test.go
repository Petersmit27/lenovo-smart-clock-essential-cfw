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
	s, problems, err := parse([]byte(`{"time_format": "12h", "time_zone": "Europe/Amsterdam", "volume": 3}`))
	if err != nil || len(problems) > 0 || s.TimeFormat != "12h" || s.Location.String() != "Europe/Amsterdam" || s.Volume != 3 {
		t.Errorf("%+v %v %v", s, problems, err)
	}

	s, problems, _ = parse([]byte(`{"time_format": "13h", "time_zone": "Mars/Base", "brightness_offset": 12, "display_off_below_lux": -1,
		"volume": 0, "snooze_minutes": 0, "ring_timeout_minutes": 0, "night_light_level": 256, "wake_light_minutes": 0, "alarms": []}`))
	if len(problems) != 10 || !reflect.DeepEqual(s, Defaults()) {
		t.Errorf("%+v %v", s, problems)
	}

	for _, broken := range []string{`{"time_format": `, `{"brightness_offset": "1"}`,
		`{"alarms": [{"time": "24:00"}]}`, `{"alarms": [{"repeat": "mon,funday"}]}`} {
		if _, _, err := parse([]byte(broken)); err == nil {
			t.Errorf("%s accepted", broken)
		}
	}
}

func TestAlarms(t *testing.T) {
	s, _, err := parse([]byte(`{"alarms": [
		{"time": "06:45", "repeat": "weekdays", "enabled": true},
		{"time": "9:05", "repeat": "sat,mon"},
		{"repeat": "daily"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	want := []Alarm{{6*60 + 45, Weekdays, true}, {9*60 + 5, 1<<time.Saturday | 1<<time.Monday, false}, {7 * 60, Daily, false}}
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
	for _, text := range []string{`"time": "09:05"`, `"repeat": "mon,sat"`, `"repeat": "weekdays"`} {
		if !strings.Contains(string(data), text) {
			t.Errorf("saved file lacks %s", text)
		}
	}
}
