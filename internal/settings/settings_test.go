package settings

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadWritesDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s, problems, err := Load(path)
	if err != nil || len(problems) > 0 || s != Defaults() {
		t.Fatalf("%+v %v %v", s, problems, err)
	}
	again, _, err := Load(path)
	if err != nil || again != Defaults() {
		t.Errorf("reading the written defaults gave %+v %v", again, err)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("%d files left in the directory", len(entries))
	}
}

func TestParse(t *testing.T) {
	s, problems, err := parse([]byte(`{"time_format": "12h", "time_zone": "Europe/Amsterdam", "alarms": []}`))
	if err != nil || len(problems) > 0 || s.TimeFormat != "12h" || s.Location.String() != "Europe/Amsterdam" {
		t.Errorf("%+v %v %v", s, problems, err)
	}

	s, problems, _ = parse([]byte(`{"time_format": "13h", "time_zone": "Mars/Base", "brightness_offset": 12, "display_off_below_lux": -1}`))
	if len(problems) != 4 || s != Defaults() {
		t.Errorf("%+v %v", s, problems)
	}

	for _, broken := range []string{`{"time_format": `, `{"brightness_offset": "1"}`} {
		if _, _, err := parse([]byte(broken)); err == nil {
			t.Errorf("%s accepted", broken)
		}
	}
}
