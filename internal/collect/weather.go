package collect

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"ai-newspaper/internal/store"
)

// Weather reads Open-Meteo (free, no account). The forecast is one item per
// day, keyed by the place's local date, so a later run the same day replaces
// it with fresher numbers.
type Weather struct {
	Client  *http.Client
	BaseURL string // tests point this at a fake server
}

const openMeteoForecast = "https://api.open-meteo.com/v1/forecast"

type openMeteo struct {
	Timezone string `json:"timezone"`
	Current  struct {
		Temperature float64 `json:"temperature_2m"`
		Apparent    float64 `json:"apparent_temperature"`
		Code        int     `json:"weather_code"`
		Wind        float64 `json:"wind_speed_10m"`
	} `json:"current"`
	Daily struct {
		Time       []string  `json:"time"`
		Code       []*int    `json:"weather_code"`
		Max        []float64 `json:"temperature_2m_max"`
		Min        []float64 `json:"temperature_2m_min"`
		RainChance []*int    `json:"precipitation_probability_max"`
		Precip     []float64 `json:"precipitation_sum"`
		WindMax    []float64 `json:"wind_speed_10m_max"`
		Sunrise    []string  `json:"sunrise"`
		Sunset     []string  `json:"sunset"`
	} `json:"daily"`
}

func (w *Weather) Collect(ctx context.Context, src store.Source) ([]store.Item, error) {
	lat, err1 := strconv.ParseFloat(src.Config["latitude"], 64)
	lon, err2 := strconv.ParseFloat(src.Config["longitude"], 64)
	if err1 != nil || err2 != nil {
		return nil, fmt.Errorf("this weather source has no valid location")
	}
	imperial := src.Config["units"] == "imperial"
	q := url.Values{}
	q.Set("latitude", strconv.FormatFloat(lat, 'f', 4, 64))
	q.Set("longitude", strconv.FormatFloat(lon, 'f', 4, 64))
	q.Set("current", "temperature_2m,apparent_temperature,weather_code,wind_speed_10m")
	q.Set("daily", "weather_code,temperature_2m_max,temperature_2m_min,precipitation_probability_max,precipitation_sum,wind_speed_10m_max,sunrise,sunset")
	q.Set("timezone", "auto")
	q.Set("forecast_days", "2")
	tUnit, wUnit, pUnit := "°C", "km/h", "mm"
	if imperial {
		q.Set("temperature_unit", "fahrenheit")
		q.Set("wind_speed_unit", "mph")
		q.Set("precipitation_unit", "inch")
		tUnit, wUnit, pUnit = "°F", "mph", "in"
	}
	base := w.BaseURL
	if base == "" {
		base = openMeteoForecast
	}
	body, err := get(ctx, w.Client, base+"?"+q.Encode(), "application/json")
	if err != nil {
		return nil, err
	}
	var r openMeteo
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("the weather service sent something unexpected")
	}
	d := r.Daily
	n := min(len(d.Time), len(d.Max), len(d.Min))
	if n == 0 {
		return nil, fmt.Errorf("the weather service sent no forecast")
	}
	day := func(i int) map[string]any {
		m := map[string]any{"date": d.Time[i], "high": round1(d.Max[i]), "low": round1(d.Min[i])}
		if i < len(d.Code) && d.Code[i] != nil {
			m["code"], m["condition"] = *d.Code[i], Condition(*d.Code[i])
		}
		if i < len(d.RainChance) && d.RainChance[i] != nil {
			m["rain_chance"] = *d.RainChance[i]
		}
		if i < len(d.Precip) {
			m["precipitation"] = round1(d.Precip[i])
		}
		if i < len(d.WindMax) {
			m["wind_max"] = round1(d.WindMax[i])
		}
		if i < len(d.Sunrise) {
			m["sunrise"] = clockTime(d.Sunrise[i])
		}
		if i < len(d.Sunset) {
			m["sunset"] = clockTime(d.Sunset[i])
		}
		return m
	}
	today := day(0)
	data := map[string]any{
		"place": src.Name, "timezone": r.Timezone,
		"units": map[string]string{"temperature": tUnit, "wind": wUnit, "precipitation": pUnit},
		"now": map[string]any{"temperature": round1(r.Current.Temperature), "feels_like": round1(r.Current.Apparent),
			"code": r.Current.Code, "condition": Condition(r.Current.Code), "wind": round1(r.Current.Wind)},
		"today": today,
	}
	if n > 1 {
		data["tomorrow"] = day(1)
	}
	title := fmt.Sprintf("%s: %s, high %.0f%s, low %.0f%s", src.Name, today["condition"], d.Max[0], tUnit, d.Min[0], tUnit)
	if today["condition"] == nil {
		title = fmt.Sprintf("%s: high %.0f%s, low %.0f%s", src.Name, d.Max[0], tUnit, d.Min[0], tUnit)
	}
	published, _ := time.Parse("2006-01-02", d.Time[0])
	return []store.Item{{ExternalID: "forecast:" + d.Time[0], Title: title, Data: data, PublishedAt: published}}, nil
}

func round1(f float64) float64 { return math.Round(f*10) / 10 }

// clockTime turns Open-Meteo's local "2026-12-08T07:12" into "07:12".
func clockTime(s string) string {
	if t, err := time.Parse("2006-01-02T15:04", s); err == nil {
		return t.Format("15:04")
	}
	return s
}

// Condition is the WMO weather code in words.
func Condition(code int) string {
	switch code {
	case 0:
		return "Clear"
	case 1:
		return "Mostly clear"
	case 2:
		return "Partly cloudy"
	case 3:
		return "Overcast"
	case 45, 48:
		return "Fog"
	case 51, 53, 55:
		return "Drizzle"
	case 56, 57:
		return "Freezing drizzle"
	case 61:
		return "Light rain"
	case 63:
		return "Rain"
	case 65:
		return "Heavy rain"
	case 66, 67:
		return "Freezing rain"
	case 71:
		return "Light snow"
	case 73:
		return "Snow"
	case 75:
		return "Heavy snow"
	case 77:
		return "Snow grains"
	case 80, 81:
		return "Rain showers"
	case 82:
		return "Heavy rain showers"
	case 85, 86:
		return "Snow showers"
	case 95:
		return "Thunderstorms"
	case 96, 99:
		return "Thunderstorms with hail"
	}
	return "Unknown"
}

// ---------------------------------------------------------------- places --

// Place is one geocoding match for the "find your town" search.
type Place struct {
	Name      string
	Region    string
	Country   string
	Latitude  float64
	Longitude float64
}

func (p Place) Label() string {
	s := p.Name
	if p.Region != "" && p.Region != p.Name {
		s += ", " + p.Region
	}
	if p.Country != "" {
		s += ", " + p.Country
	}
	return s
}

const openMeteoGeocode = "https://geocoding-api.open-meteo.com/v1/search"

// FindPlaces searches Open-Meteo's geocoder by town name.
func (w *Weather) FindPlaces(ctx context.Context, name, geocodeBase string) ([]Place, error) {
	if geocodeBase == "" {
		geocodeBase = openMeteoGeocode
	}
	q := url.Values{"name": {name}, "count": {"8"}, "language": {"en"}, "format": {"json"}}
	body, err := get(ctx, w.Client, geocodeBase+"?"+q.Encode(), "application/json")
	if err != nil {
		return nil, err
	}
	var r struct {
		Results []struct {
			Name      string  `json:"name"`
			Admin1    string  `json:"admin1"`
			Country   string  `json:"country"`
			Latitude  float64 `json:"latitude"`
			Longitude float64 `json:"longitude"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("the place search sent something unexpected")
	}
	out := make([]Place, 0, len(r.Results))
	for _, p := range r.Results {
		out = append(out, Place{p.Name, p.Admin1, p.Country, p.Latitude, p.Longitude})
	}
	return out, nil
}
