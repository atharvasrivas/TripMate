package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/atharvasrivas/tripmate/backend/internal/cache"
)

const defaultOpenMeteoBaseURL = "https://api.open-meteo.com"

// HourlyForecast represents a single hourly forecast entry from Open-Meteo.
type HourlyForecast struct {
	Time                     string  `json:"time"`
	PrecipitationProbability int     `json:"precipitation_probability"`
	PrecipitationMM          float64 `json:"precipitation_mm"`
	TemperatureC             float64 `json:"temperature_c"`
}

// WeatherForecast holds a 7-day hourly forecast for a coordinate.
type WeatherForecast struct {
	Latitude         float64          `json:"latitude"`
	Longitude        float64          `json:"longitude"`
	Timezone         string           `json:"timezone"`
	UTCOffsetSeconds int              `json:"utc_offset_seconds"`
	Hourly           []HourlyForecast `json:"hourly"`
	FetchedAt        time.Time        `json:"fetched_at"`
}

// WeatherProvider fetches hourly weather forecasts.
type WeatherProvider interface {
	GetForecast(ctx context.Context, lat, lng float64) (WeatherForecast, error)
}

// OpenMeteoClient queries Open-Meteo /v1/forecast and caches results for 30 minutes.
type OpenMeteoClient struct {
	baseURL string
	client  *http.Client
	cache   cache.Cache
	ttl     time.Duration
}

// NewOpenMeteoClient creates an Open-Meteo client with the default endpoint and 30m cache TTL.
func NewOpenMeteoClient(c cache.Cache) *OpenMeteoClient {
	return NewOpenMeteoClientWithBaseURL(defaultOpenMeteoBaseURL, nil, c)
}

// NewOpenMeteoClientWithBaseURL creates an Open-Meteo client with a custom base URL and HTTP client.
func NewOpenMeteoClientWithBaseURL(baseURL string, client *http.Client, c cache.Cache) *OpenMeteoClient {
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	return &OpenMeteoClient{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		client:  client,
		cache:   c,
		ttl:     cache.WeatherTTL,
	}
}

type openMeteoResponse struct {
	Latitude         float64 `json:"latitude"`
	Longitude        float64 `json:"longitude"`
	Timezone         string  `json:"timezone"`
	UTCOffsetSeconds int     `json:"utc_offset_seconds"`
	Hourly           struct {
		Time                     []string  `json:"time"`
		PrecipitationProbability []int     `json:"precipitation_probability"`
		Precipitation            []float64 `json:"precipitation"`
		Temperature2m            []float64 `json:"temperature_2m"`
	} `json:"hourly"`
}

// GetForecast fetches a 7-day hourly forecast with timezone=auto, using the 30-minute cache.
func (o *OpenMeteoClient) GetForecast(ctx context.Context, lat, lng float64) (WeatherForecast, error) {
	cacheKey := fmt.Sprintf("weather:%.4f:%.4f", lat, lng)
	if cached, ok, err := cache.GetJSON[WeatherForecast](ctx, o.cache, cacheKey); err == nil && ok {
		return cached, nil
	}

	u, err := url.Parse(o.baseURL + "/v1/forecast")
	if err != nil {
		return WeatherForecast{}, err
	}
	q := u.Query()
	q.Set("latitude", fmt.Sprintf("%.4f", lat))
	q.Set("longitude", fmt.Sprintf("%.4f", lng))
	q.Set("hourly", "precipitation_probability,precipitation,temperature_2m")
	q.Set("forecast_days", "7")
	q.Set("timezone", "auto")
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return WeatherForecast{}, err
	}
	resp, err := o.client.Do(req)
	if err != nil {
		return WeatherForecast{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return WeatherForecast{}, fmt.Errorf("open-meteo returned HTTP %d", resp.StatusCode)
	}

	var raw openMeteoResponse
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return WeatherForecast{}, fmt.Errorf("decode open-meteo response: %w", err)
	}

	n := len(raw.Hourly.Time)
	hourly := make([]HourlyForecast, 0, n)
	for i := 0; i < n; i++ {
		entry := HourlyForecast{Time: raw.Hourly.Time[i]}
		if i < len(raw.Hourly.PrecipitationProbability) {
			entry.PrecipitationProbability = raw.Hourly.PrecipitationProbability[i]
		}
		if i < len(raw.Hourly.Precipitation) {
			entry.PrecipitationMM = raw.Hourly.Precipitation[i]
		}
		if i < len(raw.Hourly.Temperature2m) {
			entry.TemperatureC = raw.Hourly.Temperature2m[i]
		}
		hourly = append(hourly, entry)
	}

	forecast := WeatherForecast{
		Latitude:         raw.Latitude,
		Longitude:        raw.Longitude,
		Timezone:         raw.Timezone,
		UTCOffsetSeconds: raw.UTCOffsetSeconds,
		Hourly:           hourly,
		FetchedAt:        time.Now().UTC(),
	}

	_ = cache.SetJSON(ctx, o.cache, cacheKey, forecast, o.ttl)
	return forecast, nil
}
