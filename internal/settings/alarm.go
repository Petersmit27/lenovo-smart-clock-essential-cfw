package settings

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

type Alarm struct {
	Time    MinuteOfDay `json:"time"`
	Repeat  Days        `json:"repeat"`
	Enabled bool        `json:"enabled"`
	Silent  bool        `json:"silent"`
}

// MinuteOfDay is written as "HH:MM".
type MinuteOfDay int

func (m MinuteOfDay) Hour() int   { return int(m) / 60 }
func (m MinuteOfDay) Minute() int { return int(m) % 60 }

func (m MinuteOfDay) MarshalText() ([]byte, error) {
	return fmt.Appendf(nil, "%02d:%02d", m.Hour(), m.Minute()), nil
}

func (m *MinuteOfDay) UnmarshalText(b []byte) error {
	t, err := time.Parse("15:04", string(b))
	if err != nil {
		return fmt.Errorf("alarm time %q is not HH:MM", b)
	}
	*m = MinuteOfDay(t.Hour()*60 + t.Minute())
	return nil
}

// Days has one bit per time.Weekday. No bit set means the alarm rings once.
type Days uint8

const (
	Once     Days = 0
	Weekdays Days = 0b0111110
	Weekend  Days = 0b1000001
	Daily    Days = 0b1111111
)

func (d Days) Has(w time.Weekday) bool { return d&(1<<w) != 0 }

var dayNames = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

var ruleNames = map[Days]string{Once: "once", Weekdays: "weekdays", Weekend: "weekend", Daily: "daily"}

// MarshalText gives a rule name, or the days as "mon,wed,fri".
func (d Days) MarshalText() ([]byte, error) {
	if name, ok := ruleNames[d]; ok {
		return []byte(name), nil
	}
	var days []string
	for i := 1; i <= 7; i++ {
		if d.Has(time.Weekday(i % 7)) {
			days = append(days, dayNames[i%7])
		}
	}
	return []byte(strings.Join(days, ",")), nil
}

func (d *Days) UnmarshalText(b []byte) error {
	for days, name := range ruleNames {
		if string(b) == name {
			*d = days
			return nil
		}
	}
	*d = 0
	for _, day := range strings.Split(string(b), ",") {
		i := slices.Index(dayNames, strings.TrimSpace(day))
		if i < 0 {
			return fmt.Errorf("alarm repeat %q is not once, weekdays, weekend, daily or a list like mon,wed,fri", b)
		}
		*d |= 1 << i
	}
	return nil
}
