package main

import (
	"fmt"
	"strings"
	"time"

	"smart-clock-cfw/internal/display"
)

// face shows HH:MM with the colon lit in the first half of each second, or
// --:-- while the time is not valid. Temperature, weather and alarm stay blank.
func face(now time.Time, valid, hour12, muted bool) display.Frame {
	var f display.Frame
	f.SetIcon("mic_muted", muted)
	if !valid {
		f.SetTime("----")
		f.SetColon(true)
		return f
	}
	text := now.Format("1504")
	if hour12 {
		text = fmt.Sprintf("%2d%02d", (now.Hour()+11)%12+1, now.Minute())
		f.SetIcon("am", now.Hour() < 12)
		f.SetIcon("pm", now.Hour() >= 12)
	}
	f.SetTime(text)
	f.SetColon(now.Nanosecond() < 500_000_000)
	f.SetIcon(strings.ToLower(now.Weekday().String()), true)
	return f
}

// timeValid: a time before the build date is never valid (a power cut resets
// the clock to 2015-01-01), and otherwise the time is valid once it was
// trusted at startup or synced.
func timeValid(now, buildDate time.Time, trusted bool) bool {
	return trusted && !now.Before(buildDate)
}
