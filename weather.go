package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	geoURL = "https://geocoding-api.open-meteo.com/v1/search"
	wxURL  = "https://api.open-meteo.com/v1/forecast"
)

var httpClient = &http.Client{Timeout: 15 * time.Second}

type Forecast struct {
	Timezone     string            `json:"timezone"`
	TzAbbr       string            `json:"timezone_abbreviation"`
	CurrentUnits map[string]string `json:"current_units"`
	Current      struct {
		Time     string  `json:"time"`
		Temp     float64 `json:"temperature_2m"`
		Feels    float64 `json:"apparent_temperature"`
		Humidity float64 `json:"relative_humidity_2m"`
		Code     int     `json:"weather_code"`
		Wind     float64 `json:"wind_speed_10m"`
		WindDir  float64 `json:"wind_direction_10m"`
		Precip   float64 `json:"precipitation"`
		IsDay    int     `json:"is_day"`
	} `json:"current"`
	Hourly struct {
		Time       []string  `json:"time"`
		Temp       []float64 `json:"temperature_2m"`
		PrecipProb []float64 `json:"precipitation_probability"`
		Precip     []float64 `json:"precipitation"`
		Code       []int     `json:"weather_code"`
		Wind       []float64 `json:"wind_speed_10m"`
		IsDay      []int     `json:"is_day"`
	} `json:"hourly"`
	Daily struct {
		Time       []string  `json:"time"`
		Code       []int     `json:"weather_code"`
		Max        []float64 `json:"temperature_2m_max"`
		Min        []float64 `json:"temperature_2m_min"`
		PrecipProb []float64 `json:"precipitation_probability_max"`
		PrecipSum  []float64 `json:"precipitation_sum"`
		Sunrise    []string  `json:"sunrise"`
		Sunset     []string  `json:"sunset"`
		UV         []float64 `json:"uv_index_max"`
		WindMax    []float64 `json:"wind_speed_10m_max"`
	} `json:"daily"`
}

func (f *Forecast) TempUnit() string   { return f.CurrentUnits["temperature_2m"] }
func (f *Forecast) WindUnit() string   { return f.CurrentUnits["wind_speed_10m"] }
func (f *Forecast) PrecipUnit() string { return f.CurrentUnits["precipitation"] }

func getJSON(u string, v any) error {
	resp, err := httpClient.Get(u)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

func geocode(q string) (*Location, error) {
	v := url.Values{"name": {q}, "count": {"1"}, "language": {"en"}, "format": {"json"}}
	var r struct {
		Results []struct {
			Name      string  `json:"name"`
			Country   string  `json:"country"`
			Latitude  float64 `json:"latitude"`
			Longitude float64 `json:"longitude"`
		} `json:"results"`
	}
	if err := getJSON(geoURL+"?"+v.Encode(), &r); err != nil {
		return nil, err
	}
	if len(r.Results) == 0 {
		return nil, nil
	}
	g := r.Results[0]
	return &Location{Name: g.Name, Country: g.Country, Lat: g.Latitude, Lon: g.Longitude}, nil
}

func fetchForecast(loc Location, metric bool) (*Forecast, error) {
	v := url.Values{
		"latitude":      {fmt.Sprint(loc.Lat)},
		"longitude":     {fmt.Sprint(loc.Lon)},
		"timezone":      {"auto"},
		"forecast_days": {"7"},
		"current": {"temperature_2m,apparent_temperature,relative_humidity_2m,weather_code," +
			"wind_speed_10m,wind_direction_10m,precipitation,is_day"},
		"hourly": {"temperature_2m,precipitation_probability,precipitation,weather_code,wind_speed_10m,is_day"},
		"daily": {"weather_code,temperature_2m_max,temperature_2m_min,precipitation_probability_max," +
			"precipitation_sum,sunrise,sunset,uv_index_max,wind_speed_10m_max"},
	}
	if !metric {
		v.Set("temperature_unit", "fahrenheit")
		v.Set("wind_speed_unit", "mph")
		v.Set("precipitation_unit", "inch")
	}
	var f Forecast
	if err := getJSON(wxURL+"?"+v.Encode(), &f); err != nil {
		return nil, err
	}
	return &f, nil
}

// Emoji that are always 2 cells wide (East Asian Width W), so columns line up.
var wmoTable = map[int][2]string{
	0: {"🌞", "Clear"}, 1: {"🌞", "Mainly clear"}, 2: {"⛅", "Partly cloudy"}, 3: {"⛅", "Overcast"},
	45: {"🌁", "Fog"}, 48: {"🌁", "Rime fog"},
	51: {"💧", "Light drizzle"}, 53: {"💧", "Drizzle"}, 55: {"💧", "Dense drizzle"},
	56: {"💧", "Freezing drizzle"}, 57: {"💧", "Freezing drizzle"},
	61: {"☔", "Light rain"}, 63: {"☔", "Rain"}, 65: {"☔", "Heavy rain"},
	66: {"☔", "Freezing rain"}, 67: {"☔", "Freezing rain"},
	71: {"⛄", "Light snow"}, 73: {"⛄", "Snow"}, 75: {"⛄", "Heavy snow"}, 77: {"⛄", "Snow grains"},
	80: {"☔", "Light showers"}, 81: {"☔", "Showers"}, 82: {"☔", "Violent showers"},
	85: {"⛄", "Snow showers"}, 86: {"⛄", "Heavy snow showers"},
	95: {"⚡", "Thunderstorm"}, 96: {"⚡", "Thunder + hail"}, 99: {"⚡", "Thunder + heavy hail"},
}

func wmo(code, isDay int) (icon, desc string) {
	e, ok := wmoTable[code]
	if !ok {
		return "❓", "Unknown"
	}
	if isDay == 0 && code <= 1 {
		return "🌙", e[1]
	}
	return e[0], e[1]
}

func compass(deg float64) string {
	dirs := []string{"N", "NE", "E", "SE", "S", "SW", "W", "NW"}
	return dirs[int(float64(int(deg)%360)/45+0.5)%8]
}

// hourStart is the index of the current hour in the hourly arrays.
func hourStart(f *Forecast) int {
	now := f.Current.Time
	if len(now) >= 13 {
		now = now[:13]
	}
	for i, t := range f.Hourly.Time {
		if len(t) >= 13 && t[:13] >= now {
			return i
		}
	}
	return 0
}

func at[T any](s []T, i int) T {
	var zero T
	if i < 0 || i >= len(s) {
		return zero
	}
	return s[i]
}

func clock(ts string) string {
	if len(ts) >= 16 {
		return ts[11:16]
	}
	return ts
}

// weatherContext is the plain-text forecast handed to the AI.
func weatherContext(loc Location, f *Forecast) string {
	tu, wu, pu := f.TempUnit(), f.WindUnit(), f.PrecipUnit()
	c := f.Current
	var b strings.Builder
	fmt.Fprintf(&b, "Location: %s (lat %.2f, lon %.2f), timezone %s\n", loc.Label(), loc.Lat, loc.Lon, f.Timezone)
	fmt.Fprintf(&b, "Local time now: %s\n", c.Time)
	_, desc := wmo(c.Code, c.IsDay)
	fmt.Fprintf(&b, "Current: %s, %.1f%s (feels %.1f%s), humidity %.0f%%, wind %.0f %s %s, precip %.1f %s\n\n",
		desc, c.Temp, tu, c.Feels, tu, c.Humidity, c.Wind, wu, compass(c.WindDir), c.Precip, pu)
	b.WriteString("Next 24 hours (hourly): time | condition | temp | precip chance | precip | wind\n")
	h := f.Hourly
	s := hourStart(f)
	for i := s; i < s+24 && i < len(h.Time); i++ {
		_, d := wmo(at(h.Code, i), 1)
		fmt.Fprintf(&b, "%s | %s | %.1f%s | %.0f%% | %.1f %s | %.0f %s\n",
			clock(h.Time[i]), d, at(h.Temp, i), tu, at(h.PrecipProb, i), at(h.Precip, i), pu, at(h.Wind, i), wu)
	}
	b.WriteString("\n7-day: date | condition | min/max | precip chance | precip sum | UV | max wind | sunrise/sunset\n")
	d := f.Daily
	for i, day := range d.Time {
		_, desc := wmo(at(d.Code, i), 1)
		fmt.Fprintf(&b, "%s | %s | %.1f/%.1f%s | %.0f%% | %.1f %s | %.0f | %.0f %s | %s/%s\n",
			day, desc, at(d.Min, i), at(d.Max, i), tu, at(d.PrecipProb, i), at(d.PrecipSum, i), pu,
			at(d.UV, i), at(d.WindMax, i), wu, clock(at(d.Sunrise, i)), clock(at(d.Sunset, i)))
	}
	return b.String()
}

type JSONForecast struct {
	Location Location `json:"location"`
	Metric   bool     `json:"metric"`
	Timezone string   `json:"timezone"`
	Units    struct {
		Temp   string `json:"temp"`
		Wind   string `json:"wind"`
		Precip string `json:"precip"`
	} `json:"units"`
	Current struct {
		Time     string  `json:"time"`
		Temp     float64 `json:"temp"`
		Feels    float64 `json:"feels"`
		Humidity float64 `json:"humidity"`
		Code     int     `json:"code"`
		Icon     string  `json:"icon"`
		Desc     string  `json:"desc"`
		Wind     float64 `json:"wind"`
		WindDir  string  `json:"wind_dir"`
		Precip   float64 `json:"precip"`
		IsDay    int     `json:"is_day"`
	} `json:"current"`
	Hourly []JSONHour `json:"hourly"`
	Daily  []JSONDay  `json:"daily"`
}

type JSONHour struct {
	Time       string  `json:"time"`
	Clock      string  `json:"clock"`
	Temp       float64 `json:"temp"`
	PrecipProb float64 `json:"precip_prob"`
	Precip     float64 `json:"precip"`
	Code       int     `json:"code"`
	Icon       string  `json:"icon"`
	Desc       string  `json:"desc"`
	Wind       float64 `json:"wind"`
	IsDay      int     `json:"is_day"`
}

type JSONDay struct {
	Date       string  `json:"date"`
	Code       int     `json:"code"`
	Icon       string  `json:"icon"`
	Desc       string  `json:"desc"`
	Min        float64 `json:"min"`
	Max        float64 `json:"max"`
	PrecipProb float64 `json:"precip_prob"`
	PrecipSum  float64 `json:"precip_sum"`
	UV         float64 `json:"uv"`
	WindMax    float64 `json:"wind_max"`
	Sunrise    string  `json:"sunrise"`
	Sunset     string  `json:"sunset"`
}

func buildJSONForecast(loc Location, metric bool, f *Forecast) JSONForecast {
	out := JSONForecast{
		Location: loc,
		Metric:   metric,
		Timezone: f.Timezone,
	}
	out.Units.Temp = f.TempUnit()
	out.Units.Wind = f.WindUnit()
	out.Units.Precip = f.PrecipUnit()

	c := f.Current
	cIcon, cDesc := wmo(c.Code, c.IsDay)
	out.Current.Time = c.Time
	out.Current.Temp = c.Temp
	out.Current.Feels = c.Feels
	out.Current.Humidity = c.Humidity
	out.Current.Code = c.Code
	out.Current.Icon = cIcon
	out.Current.Desc = cDesc
	out.Current.Wind = c.Wind
	out.Current.WindDir = compass(c.WindDir)
	out.Current.Precip = c.Precip
	out.Current.IsDay = c.IsDay

	h := f.Hourly
	s := hourStart(f)
	for i := s; i < s+24 && i < len(h.Time); i++ {
		code := at(h.Code, i)
		isDay := at(h.IsDay, i)
		icon, desc := wmo(code, isDay)
		out.Hourly = append(out.Hourly, JSONHour{
			Time:       h.Time[i],
			Clock:      clock(h.Time[i]),
			Temp:       at(h.Temp, i),
			PrecipProb: at(h.PrecipProb, i),
			Precip:     at(h.Precip, i),
			Code:       code,
			Icon:       icon,
			Desc:       desc,
			Wind:       at(h.Wind, i),
			IsDay:      isDay,
		})
	}

	d := f.Daily
	for i, day := range d.Time {
		code := at(d.Code, i)
		icon, desc := wmo(code, 1)
		out.Daily = append(out.Daily, JSONDay{
			Date:       day,
			Code:       code,
			Icon:       icon,
			Desc:       desc,
			Min:        at(d.Min, i),
			Max:        at(d.Max, i),
			PrecipProb: at(d.PrecipProb, i),
			PrecipSum:  at(d.PrecipSum, i),
			UV:         at(d.UV, i),
			WindMax:    at(d.WindMax, i),
			Sunrise:    clock(at(d.Sunrise, i)),
			Sunset:     clock(at(d.Sunset, i)),
		})
	}
	return out
}
