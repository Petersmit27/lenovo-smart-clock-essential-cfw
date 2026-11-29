package weather

import (
	"os"
	"strings"
	"testing"
	"time"

	"smart-clock-cfw/internal/settings"
)

func TestIcons(t *testing.T) {
	for code, want := range map[int]string{0: "sun", 1: "sun cloudy", 2: "sun cloudy", 3: "cloudy", 45: "fog", 48: "fog",
		51: "rain", 67: "rain", 80: "rain", 82: "rain", 71: "snow", 77: "snow", 85: "snow", 86: "snow",
		95: "thunderstorm", 99: "thunderstorm", 4: "", 68: "", 83: "", 100: ""} {
		if got := strings.Join(Icons(code), " "); got != want {
			t.Errorf("Icons(%d) = %q, want %q", code, got, want)
		}
	}
}

func TestParseFeed(t *testing.T) {
	now := time.Date(2026, 11, 29, 19, 30, 0, 0, time.UTC)
	for _, tc := range []struct {
		place settings.Place
		want  string
	}{
		{settings.Place{Name: "Utrecht, Gemeente Utrecht, Utrecht, The Netherlands", Latitude: 52.09083, Longitude: 5.12222}, "yellow"},
		{settings.Place{Name: "Rotterdam, Gemeente Rotterdam, South Holland, The Netherlands", Latitude: 51.9225, Longitude: 4.47917}, "yellow"},
		{settings.Place{Name: "Groningen, Gemeente Groningen, Groningen, The Netherlands", Latitude: 53.21917, Longitude: 6.56667}, ""},
		{settings.Place{Name: "Höxter, Kreis Höxter, Regierungsbezirk Detmold, North Rhine-Westphalia, Germany", Latitude: 51.77, Longitude: 9.38}, "orange"},
		{settings.Place{Name: "Kassel, Kreisfreie Stadt Kassel, Regierungsbezirk Kassel, Hesse, Germany", Latitude: 51.32, Longitude: 9.5}, ""},
		{settings.Place{Name: "Arlon, Luxembourg, Wallonia, Belgium", Latitude: 49.68, Longitude: 5.82}, ""},
	} {
		alerts, err := parseSample(t, tc.place, now)
		got := ""
		if len(alerts) > 0 {
			got = alerts[0].Level
		}
		if err != nil || len(alerts) > 1 || got != tc.want {
			t.Errorf("%s: %+v %v, want %q", tc.place.Name, alerts, err, tc.want)
		}
	}

	alerts, _ := parseSample(t, settings.Place{Name: "Utrecht", Latitude: 52.09083, Longitude: 5.12222}, now)
	a := Alerts{Alerts: alerts}
	if len(alerts) != 1 || alerts[0].Headline != "Yellow Fog Warning issued for The Netherlands - Western Netherlands and parts of: North Brabant" ||
		alerts[0].Area != "Western Netherlands and parts of: North Brabant" || !alerts[0].Onset.Equal(time.Date(2026, 11, 29, 18, 0, 0, 0, time.UTC)) ||
		!alerts[0].Expires.Equal(time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)) {
		t.Errorf("%+v", alerts)
	}
	for at, want := range map[time.Time]bool{now: true, time.Date(2026, 11, 29, 17, 59, 0, 0, time.UTC): false,
		time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC): false} {
		if a.ActiveAt(at) != want {
			t.Errorf("ActiveAt(%s) = %t", at, !want)
		}
	}
	if alerts, _ := parseSample(t, settings.Place{Name: "Utrecht", Latitude: 52.09, Longitude: 5.12}, time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)); len(alerts) != 0 {
		t.Errorf("expired alerts kept: %+v", alerts)
	}
}

func parseSample(t *testing.T, p settings.Place, now time.Time) ([]Alert, error) {
	f, err := os.Open("testdata/meteoalarm.atom")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	return parseFeed(f, p, now)
}

func TestContains(t *testing.T) {
	square := "0,0 0,1 1,1 1,0 0,0"
	for _, tc := range []struct {
		lat, lon float64
		want     bool
	}{{0.5, 0.5, true}, {1.5, 0.5, false}, {0.5, -0.1, false}, {0.99, 0.01, true}} {
		if contains(square, tc.lat, tc.lon) != tc.want {
			t.Errorf("%v,%v: %t", tc.lat, tc.lon, !tc.want)
		}
	}
	if contains("0,0 0,x 1,1", 0.5, 0.5) {
		t.Error("broken polygon matched")
	}
}

func TestHasFeed(t *testing.T) {
	if !HasFeed("NL") || !HasFeed("GB") || HasFeed("US") || HasFeed("") {
		t.Error("HasFeed")
	}
}
