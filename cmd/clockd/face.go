package main

import (
	"fmt"
	"strings"
	"time"

	"smart-clock-cfw/internal/display"
)

// face shows HH:MM with the colon lit in the first half of each second, or
// --:-- while the time is not valid. Temperature and weather stay blank.
func face(now time.Time, valid, hour12, muted, alarmIcon bool) display.Frame {
	var f display.Frame
	if !valid {
		f.SetTime("----")
		f.SetColon(true)
	} else {
		f = clockFrame(clockText(now.Hour(), now.Minute(), hour12), now.Hour(), hour12)
		f.SetColon(now.Nanosecond() < 500_000_000)
		f.SetIcon(weekdayIcon(now.Weekday()), true)
	}
	f.SetIcon("mic_muted", muted)
	f.SetIcon("alarm", alarmIcon)
	return f
}

// clockText is four characters for the time digits: with a leading zero in
// 24-hour format, without in 12-hour format.
func clockText(hour, minute int, hour12 bool) string {
	if hour12 {
		return fmt.Sprintf("%2d%02d", (hour+11)%12+1, minute)
	}
	return fmt.Sprintf("%02d%02d", hour, minute)
}

// clockFrame shows text with a steady colon, and AM or PM in 12-hour format.
func clockFrame(text string, hour int, hour12 bool) display.Frame {
	var f display.Frame
	f.SetTime(text)
	f.SetColon(true)
	f.SetIcon("am", hour12 && hour < 12)
	f.SetIcon("pm", hour12 && hour >= 12)
	return f
}

func weekdayIcon(d time.Weekday) string {
	return strings.ToLower(d.String())
}

// timeValid: a time before the build date is never valid (a power cut resets
// the clock to 2015-01-01), and otherwise the time is valid once it was
// trusted at startup or synced.
func timeValid(now, buildDate time.Time, trusted bool) bool {
	return trusted && !now.Before(buildDate)
}
