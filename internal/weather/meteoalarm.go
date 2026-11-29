package weather

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"smart-clock-cfw/internal/settings"
)

type Alert struct {
	Level    string
	Headline string
	Area     string
	Onset    time.Time
	Expires  time.Time
}

type Alerts struct {
	Alerts   []Alert
	Source   string
	Received time.Time
}

// ActiveAt reports whether a yellow, orange or red alert is in force at t.
func (a Alerts) ActiveAt(t time.Time) bool {
	return slices.ContainsFunc(a.Alerts, func(al Alert) bool { return !t.Before(al.Onset) && t.Before(al.Expires) })
}

// feeds maps ISO country codes to MeteoAlarm's feed names.
var feeds = map[string]string{
	"AD": "andorra", "AT": "austria", "BE": "belgium", "BA": "bosnia-herzegovina", "BG": "bulgaria", "HR": "croatia",
	"CY": "cyprus", "CZ": "czechia", "DK": "denmark", "EE": "estonia", "FI": "finland", "FR": "france", "DE": "germany",
	"GR": "greece", "HU": "hungary", "IS": "iceland", "IE": "ireland", "IL": "israel", "IT": "italy", "LV": "latvia",
	"LT": "lithuania", "LU": "luxembourg", "MT": "malta", "MD": "moldova", "ME": "montenegro", "NL": "netherlands",
	"NO": "norway", "PL": "poland", "PT": "portugal", "MK": "republic-of-north-macedonia", "RO": "romania", "RS": "serbia",
	"SK": "slovakia", "SI": "slovenia", "ES": "spain", "SE": "sweden", "CH": "switzerland", "UA": "ukraine", "GB": "united-kingdom",
}

// HasFeed reports whether MeteoAlarm has a feed for the ISO country code.
func HasFeed(country string) bool {
	_, ok := feeds[country]
	return ok
}

// FetchAlerts gets the MeteoAlarm feed of the place's country and keeps the
// alerts for the place that have not expired.
func FetchAlerts(p settings.Place) (Alerts, error) {
	feed, ok := feeds[p.Country]
	if !ok {
		return Alerts{}, fmt.Errorf("MeteoAlarm has no feed for country %q", p.Country)
	}
	body, err := get("https://feeds.meteoalarm.org/feeds/meteoalarm-legacy-atom-" + feed)
	if err != nil {
		return Alerts{}, err
	}
	now := time.Now()
	alerts, err := parseFeed(bytes.NewReader(body), p, now)
	return Alerts{Alerts: alerts, Source: "MeteoAlarm", Received: now}, err
}

type entry struct {
	Title    string    `xml:"title"`
	AreaDesc string    `xml:"areaDesc"`
	Polygons []string  `xml:"polygon"`
	Type     string    `xml:"message_type"`
	Onset    time.Time `xml:"onset"`
	Expires  time.Time `xml:"expires"`
}

// parseFeed keeps the entries for the place: one of their polygons contains
// it, or, for entries without polygons, their area description is one of the
// names in the place (town, municipality, district, province).
// The level is the first word of the title: MeteoAlarm's legacy feed carries
// the awareness level only there, and CAP severity does not follow it.
func parseFeed(r io.Reader, p settings.Place, now time.Time) ([]Alert, error) {
	names := strings.Split(strings.ToLower(p.Name), ", ")
	var alerts []Alert
	dec := xml.NewDecoder(r)
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return alerts, nil
		}
		if err != nil {
			return nil, err
		}
		start, ok := tok.(xml.StartElement)
		if !ok || start.Name.Local != "entry" {
			continue
		}
		var e entry
		if err := dec.DecodeElement(&e, &start); err != nil {
			return nil, err
		}
		level, _, _ := strings.Cut(strings.ToLower(e.Title), " ")
		if !slices.Contains([]string{"yellow", "orange", "red"}, level) || e.Type == "Cancel" || !now.Before(e.Expires) {
			continue
		}
		inArea := slices.ContainsFunc(e.Polygons, func(poly string) bool { return contains(poly, p.Latitude, p.Longitude) })
		if len(e.Polygons) == 0 {
			inArea = slices.Contains(names, strings.ToLower(e.AreaDesc))
		}
		a := Alert{Level: level, Headline: e.Title, Area: e.AreaDesc, Onset: e.Onset, Expires: e.Expires}
		if inArea && !slices.Contains(alerts, a) {
			alerts = append(alerts, a)
		}
	}
}

// contains tests a point against a CAP polygon ("lat,lon lat,lon ...") by
// counting the edges a ray to the east crosses.
func contains(polygon string, lat, lon float64) bool {
	var ys, xs []float64
	for pair := range strings.FieldsSeq(polygon) {
		y, x, _ := strings.Cut(pair, ",")
		fy, err1 := strconv.ParseFloat(y, 64)
		fx, err2 := strconv.ParseFloat(x, 64)
		if err1 != nil || err2 != nil {
			return false
		}
		ys, xs = append(ys, fy), append(xs, fx)
	}
	inside := false
	for i, j := 0, len(ys)-1; i < len(ys); j, i = i, i+1 {
		if (ys[i] > lat) != (ys[j] > lat) && lon < xs[j]+(lat-ys[j])*(xs[i]-xs[j])/(ys[i]-ys[j]) {
			inside = !inside
		}
	}
	return inside
}
