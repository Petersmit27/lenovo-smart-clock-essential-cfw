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
	TimeFormat         string  `json:"time_format"`
	TimeZone           string  `json:"time_zone"`
	TimeServer         string  `json:"time_server"`
	BrightnessOffset   int     `json:"brightness_offset"`
	DisplayOffBelowLux float64 `json:"display_off_below_lux"`
	// Location is loaded once from TimeZone; the system zone when it is empty.
	Location *time.Location `json:"-"`
}

func Defaults() Settings {
	return Settings{TimeFormat: "24h", Location: time.Local}
}

// Load writes the defaults when the file does not exist, so that every key is
// there to edit. Keys missing from the file keep their default, and invalid
// values are replaced by the default and reported in problems.
// A value of the wrong JSON type rejects the whole file.
func Load(path string) (s Settings, problems []string, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		data, _ = json.MarshalIndent(Defaults(), "", "  ")
		err = writeFile(path, append(data, '\n'))
	}
	if err != nil {
		return Defaults(), nil, err
	}
	return parse(data)
}

func parse(data []byte) (Settings, []string, error) {
	s := Defaults()
	if err := json.Unmarshal(data, &s); err != nil {
		return Defaults(), nil, err
	}
	var problems []string
	if s.TimeFormat != "24h" && s.TimeFormat != "12h" {
		problems = append(problems, fmt.Sprintf("time_format %q is not \"24h\" or \"12h\"", s.TimeFormat))
		s.TimeFormat = "24h"
	}
	if s.TimeZone != "" {
		loc, err := time.LoadLocation(s.TimeZone)
		if err != nil {
			problems = append(problems, fmt.Sprintf("time_zone: %v", err))
			s.TimeZone, loc = "", time.Local
		}
		s.Location = loc
	}
	if s.BrightnessOffset < -9 || s.BrightnessOffset > 9 {
		problems = append(problems, fmt.Sprintf("brightness_offset %d is outside -9 to 9", s.BrightnessOffset))
		s.BrightnessOffset = 0
	}
	if s.DisplayOffBelowLux < 0 {
		problems = append(problems, fmt.Sprintf("display_off_below_lux %g is negative", s.DisplayOffBelowLux))
		s.DisplayOffBelowLux = 0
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
