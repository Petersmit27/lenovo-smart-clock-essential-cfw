package weather

import (
	"math"
	"slices"
	"testing"
)

func TestConditionIcons(t *testing.T) {
	for condition, want := range map[string][]string{
		"sunny":           {"sun"},
		"clear-night":     {"sun"},
		"partlycloudy":    {"cloudy"},
		"cloudy":          {"cloudy"},
		"fog":             {"fog"},
		"rainy":           {"rain"},
		"pouring":         {"rain"},
		"snowy":           {"snow"},
		"snowy-rainy":     {"snow", "rain"},
		"hail":            {"snow"},
		"lightning":       {"thunderstorm"},
		"lightning-rainy": {"thunderstorm", "rain"},
		"windy":           {"wind"},
		"windy-variant":   {"cloudy", "wind"},
		"exceptional":     nil,
		"Sunny":           nil,
		"<b>":             nil,
	} {
		if got := ConditionIcons(condition); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", condition, got, want)
		}
	}
}

func TestFromHomeAssistant(t *testing.T) {
	nan := math.NaN()
	for _, c := range []struct {
		name                  string
		temp, tempUnit        string
		wind, windUnit        string
		wantCelsius, wantWind float64
	}{
		{"celsius, km/h", "12.4", "°C", "10", "km/h", 12.4, 10},
		{"negative", "-7.5", "°C", "0", "km/h", -7.5, 0},
		{"fahrenheit", "212", "°F", "10", "mph", 100, 16.09344},
		{"fahrenheit below zero", "-40", "°F", "5", "m/s", -40, 18},
		{"knots", "0", "°C", "20", "kn", 0, 37.04},
		{"feet per second", "1", "°C", "10", "ft/s", 1, 10.9728},
		{"Beaufort 6 is strong", "1", "°C", "6", "Beaufort", 1, 44.24},
		{"Beaufort 5 is not", "1", "°C", "5", "Beaufort", 1, 33.65},
		{"no unit", "12", "", "10", "", nan, nan},
		{"unknown unit", "12", "°X", "10", "furlong/fortnight", nan, nan},
		{"missing", "", "°C", "", "km/h", nan, nan},
		{"None after removal", "None", "°C", "None", "km/h", nan, nan},
		{"not numbers", "warm", "°C", "calm", "km/h", nan, nan},
		{"NaN and infinity", "nan", "°C", "inf", "km/h", nan, nan},
		{"huge", "1e300", "°C", "-1e300", "km/h", nan, nan},
		{"negative wind", "1", "°C", "-5", "km/h", 1, nan},
	} {
		w := FromHomeAssistant(map[string]string{"": "rainy", "temperature": c.temp, "temperature_unit": c.tempUnit, "wind_speed": c.wind, "wind_speed_unit": c.windUnit})
		if !near(w.Celsius, c.wantCelsius) || !near(w.WindKmh, c.wantWind) || w.Condition != "rainy" {
			t.Errorf("%s: %.2f °C, %.2f km/h, %q; want %.2f, %.2f", c.name, w.Celsius, w.WindKmh, w.Condition, c.wantCelsius, c.wantWind)
		}
	}
}

func near(a, b float64) bool {
	return math.IsNaN(a) && math.IsNaN(b) || math.Abs(a-b) < 0.01
}

func TestAlertFromHomeAssistant(t *testing.T) {
	for _, c := range []struct {
		state, text string
		warning     bool
	}{
		{"on", "binary_sensor.storm is on", true},
		{"off", "", false},
		{"Off", "", false},
		{"none", "", false},
		{"0", "", false},
		{"0.0", "", false},
		{"false", "", false},
		{"green", "green", true},
		{"", "", false},
		{"Orange wind warning", "Orange wind warning", true},
		{"2", "2", true},
	} {
		text, warning := AlertFromHomeAssistant("binary_sensor.storm", c.state)
		if text != c.text || warning != c.warning {
			t.Errorf("%q: %q %t, want %q %t", c.state, text, warning, c.text, c.warning)
		}
	}
	for state, known := range map[string]bool{"unavailable": false, "unknown": false, "None": false, "none": true, "": true, "off": true} {
		if Known(state) != known {
			t.Errorf("Known(%q) = %t", state, !known)
		}
	}
}
