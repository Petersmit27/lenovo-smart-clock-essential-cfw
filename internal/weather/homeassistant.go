package weather

import (
	"math"
	"slices"
	"strconv"
	"strings"
)

// The attributes of a Home Assistant weather entity that the clock reads;
// "" is the state, the condition.
var HomeAssistantAttributes = []string{"", "temperature", "temperature_unit", "wind_speed", "wind_speed_unit"}

// conditionIcons maps Home Assistant's weather conditions to display icons.
var conditionIcons = map[string][]string{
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
}

// ConditionIcons gives the display icons for a Home Assistant weather
// condition; an unknown condition gives none.
func ConditionIcons(condition string) []string {
	return conditionIcons[condition]
}

// kmhPer converts Home Assistant's wind speed units, those its weather
// entities allow, to km/h. Beaufort is converted on its own.
var kmhPer = map[string]float64{"km/h": 1, "m/s": 3.6, "mph": 1.609344, "kn": 1.852, "ft/s": 1.09728}

// Known reports whether a state from Home Assistant is one: not
// unavailable, unknown, or None, which it sends when the entity or
// attribute is removed.
func Known(state string) bool {
	return !slices.Contains([]string{"unavailable", "unknown", "None"}, state)
}

// FromHomeAssistant reads a weather entity's state and attributes, keyed as
// in HomeAssistantAttributes. A temperature or wind speed that is missing,
// not a number or has no known unit is NaN.
func FromHomeAssistant(values map[string]string) Current {
	c := Current{Condition: values[""], Celsius: math.NaN(), WindKmh: math.NaN()}
	if t, ok := number(values["temperature"]); ok {
		switch values["temperature_unit"] {
		case "°C":
			c.Celsius = t
		case "°F":
			c.Celsius = (t - 32) * 5 / 9
		}
	}
	if v, ok := number(values["wind_speed"]); ok && v >= 0 {
		unit := values["wind_speed_unit"]
		if f, known := kmhPer[unit]; known {
			c.WindKmh = v * f
		} else if unit == "Beaufort" {
			c.WindKmh = 0.836 * math.Pow(v, 1.5) * 3.6
		}
	}
	return c
}

// number takes a finite value of at most 1000, so that nothing Home
// Assistant sends can overflow the conversion to whole degrees.
func number(s string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return v, err == nil && !math.IsNaN(v) && math.Abs(v) <= 1000
}

// AlertFromHomeAssistant reads an alert entity's state: off, none, false,
// zero and an empty state are no warning; any other known state is one. The
// text is the state, or for "on", which says nothing by itself, the entity
// that is on.
func AlertFromHomeAssistant(entity, state string) (text string, warning bool) {
	switch s := strings.ToLower(strings.TrimSpace(state)); s {
	case "", "off", "none", "false":
		return "", false
	case "on":
		return entity + " is on", true
	default:
		if v, err := strconv.ParseFloat(s, 64); err == nil && v == 0 {
			return "", false
		}
	}
	return state, true
}
