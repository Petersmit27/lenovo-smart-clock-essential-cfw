// Package weather gets the current weather from Open-Meteo and weather
// warnings from MeteoAlarm.
package weather

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"smart-clock-cfw/internal/settings"
)

// Current is the weather at the location: a WMO weather code from
// Open-Meteo, or a condition from Home Assistant. Celsius and WindKmh are
// NaN when Home Assistant does not give them.
type Current struct {
	Celsius   float64
	Code      int
	Condition string
	WindKmh   float64
	Source    string
	Received  time.Time
}

const userAgent = "smart-clock-cfw clockd"

var client = &http.Client{Timeout: 30 * time.Second}

func get(rawURL string) ([]byte, error) {
	start := time.Now()
	req, err := http.NewRequest("GET", rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	log.Printf("GET %s: %s, %d bytes in %s", rawURL, resp.Status, len(body), time.Since(start).Round(time.Millisecond))
	if err == nil && resp.StatusCode != http.StatusOK {
		err = fmt.Errorf("%s", resp.Status)
	}
	return body, err
}

// Geocode finds a place by name with Open-Meteo's geocoding API. A query
// such as "Utrecht, NL" limits the search to a country.
func Geocode(query string) (settings.Place, error) {
	params := url.Values{"count": {"1"}, "language": {"en"}, "format": {"json"}}
	name, country, found := strings.Cut(query, ",")
	if country = strings.TrimSpace(country); found && len(country) == 2 {
		params.Set("countryCode", strings.ToUpper(country))
	} else {
		name = query
	}
	params.Set("name", strings.TrimSpace(name))
	body, err := get("https://geocoding-api.open-meteo.com/v1/search?" + params.Encode())
	if err != nil {
		return settings.Place{}, err
	}
	var reply struct {
		Results []struct {
			Name, Admin1, Admin2, Admin3, Admin4, Country string
			CountryCode                                   string `json:"country_code"`
			Latitude, Longitude                           float64
			Timezone                                      string
		}
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return settings.Place{}, err
	}
	if len(reply.Results) == 0 {
		return settings.Place{}, fmt.Errorf("no place named %q", query)
	}
	r := reply.Results[0]
	var parts []string
	for _, p := range []string{r.Name, r.Admin4, r.Admin3, r.Admin2, r.Admin1, r.Country} {
		if p != "" && (len(parts) == 0 || parts[len(parts)-1] != p) {
			parts = append(parts, p)
		}
	}
	return settings.Place{Query: query, Name: strings.Join(parts, ", "), Latitude: r.Latitude, Longitude: r.Longitude,
		Country: r.CountryCode, TimeZone: r.Timezone}, nil
}

// Fetch gets the current weather from Open-Meteo, with its default choice of
// weather models.
func Fetch(p settings.Place) (Current, error) {
	body, err := get(fmt.Sprintf("https://api.open-meteo.com/v1/forecast?latitude=%.4f&longitude=%.4f&current=temperature_2m,weather_code,wind_speed_10m",
		p.Latitude, p.Longitude))
	if err != nil {
		return Current{}, err
	}
	var reply struct {
		Current *struct {
			Temperature float64 `json:"temperature_2m"`
			Code        int     `json:"weather_code"`
			Wind        float64 `json:"wind_speed_10m"`
		}
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return Current{}, err
	}
	if reply.Current == nil {
		return Current{}, fmt.Errorf("no current weather in the reply")
	}
	c := reply.Current
	return Current{Celsius: c.Temperature, Code: c.Code, WindKmh: c.Wind,
		Source: "Open-Meteo", Received: time.Now()}, nil
}

// Icons maps a WMO weather code to display icon names; codes without an icon
// give none.
func Icons(code int) []string {
	switch {
	case code == 0 || code == 1:
		return []string{"sun"}
	case code == 2 || code == 3:
		return []string{"cloudy"}
	case code == 45 || code == 48:
		return []string{"fog"}
	case code >= 51 && code <= 67, code >= 80 && code <= 82:
		return []string{"rain"}
	case code >= 71 && code <= 77, code == 85 || code == 86:
		return []string{"snow"}
	case code >= 95 && code <= 99:
		return []string{"thunderstorm"}
	}
	return nil
}
