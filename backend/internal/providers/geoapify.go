package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/atharvasrivas/tripmate/backend/internal/cache"
)

const (
	// RainBufferMultiplier scales travel durations during rain disruptions.
	RainBufferMultiplier = 1.35

	defaultIndoorCategories = "entertainment.museum,entertainment.culture,commercial.shopping_mall,catering.cafe,service.beauty.spa,commercial.art"
	defaultRadiusMeters     = 5000
	defaultPlacesLimit      = 15
	defaultCallTimeout      = 6 * time.Second
)

// Coordinate represents a geographic point.
type Coordinate struct {
	Lat float64 `json:"lat"`
	Lng float64 `json:"lng"`
}

// MatrixCell holds travel distance and duration (raw and rain-buffered) for one source-target pair.
type MatrixCell struct {
	SourceIndex     int     `json:"source_index"`
	TargetIndex     int     `json:"target_index"`
	DistanceMeters  float64 `json:"distance_meters"`
	RawSeconds      float64 `json:"raw_seconds"`
	BufferedSeconds float64 `json:"buffered_seconds"`
	DurationMins    int     `json:"duration_mins"`
	RainBuffered    bool    `json:"rain_buffered"`
}

// RouteResult holds a GeoJSON FeatureCollection polyline and summary metrics from Geoapify Routing.
type RouteResult struct {
	GeoJSON         json.RawMessage `json:"geojson"`
	DistanceMeters  float64         `json:"distance_meters"`
	RawSeconds      float64         `json:"raw_seconds"`
	BufferedSeconds float64         `json:"buffered_seconds"`
	DurationMins    int             `json:"duration_mins"`
	RainBuffered    bool            `json:"rain_buffered"`
}

// CandidateVenue pairs an indoor candidate place with its matrix travel time and opening-hours evaluation.
type CandidateVenue struct {
	Place       GeocodedPlace `json:"place"`
	Matrix      *MatrixCell   `json:"matrix,omitempty"`
	HoursStatus HoursStatus   `json:"hours_status"`
}

// RescueBundle aggregates concurrently fetched weather, indoor venues, matrix timings, and hours checks.
type RescueBundle struct {
	Weather    WeatherForecast  `json:"weather"`
	Candidates []CandidateVenue `json:"candidates"`
}

// GeoapifyClient calls Geoapify Places (6h cache), Route Matrix, and Routing APIs.
type GeoapifyClient struct {
	apiKey  string
	baseURL string
	client  *http.Client
	cache   cache.Cache
	ttl     time.Duration
}

// NewGeoapifyClient creates a GeoapifyClient with the default endpoint and 6-hour Places cache TTL.
func NewGeoapifyClient(apiKey string, c cache.Cache) *GeoapifyClient {
	return NewGeoapifyClientWithBaseURL(apiKey, defaultGeoapifyBaseURL, nil, c)
}

// NewGeoapifyClientWithBaseURL allows overriding the base URL and HTTP client for tests.
func NewGeoapifyClientWithBaseURL(apiKey, baseURL string, client *http.Client, c cache.Cache) *GeoapifyClient {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &GeoapifyClient{
		apiKey:  strings.TrimSpace(apiKey),
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		client:  client,
		cache:   c,
		ttl:     cache.PlacesTTL,
	}
}

// SearchIndoorVenues queries 10-15 nearby enclosed/indoor venues and caches results for 6 hours.
func (g *GeoapifyClient) SearchIndoorVenues(ctx context.Context, lat, lng float64, radiusMeters, limit int) ([]GeocodedPlace, error) {
	if g.apiKey == "" {
		return nil, ErrGeoapifyNotConfigured
	}
	if radiusMeters <= 0 {
		radiusMeters = defaultRadiusMeters
	}
	if limit <= 0 || limit > 30 {
		limit = defaultPlacesLimit
	}

	cacheKey := fmt.Sprintf("places:indoor:%.4f:%.4f:%d:%d", lat, lng, radiusMeters, limit)
	if cached, ok, err := cache.GetJSON[[]GeocodedPlace](ctx, g.cache, cacheKey); err == nil && ok {
		return cached, nil
	}

	u, err := url.Parse(g.baseURL + "/v2/places")
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("categories", defaultIndoorCategories)
	q.Set("filter", fmt.Sprintf("circle:%.6f,%.6f,%d", lng, lat, radiusMeters))
	q.Set("limit", fmt.Sprintf("%d", limit))
	q.Set("apiKey", g.apiKey)
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("geoapify places returned HTTP %d", resp.StatusCode)
	}

	var fc geoapifyFeatureCollection
	if err := json.NewDecoder(resp.Body).Decode(&fc); err != nil {
		return nil, fmt.Errorf("decode geoapify places: %w", err)
	}

	places := make([]GeocodedPlace, 0, len(fc.Features))
	for _, f := range fc.Features {
		p := f.Properties
		name := strings.TrimSpace(p.Name)
		placeID := strings.TrimSpace(p.PlaceID)
		if name == "" || placeID == "" {
			continue
		}
		hours := strings.TrimSpace(p.OpeningHours)
		if hours == "" {
			hours = strings.TrimSpace(p.Datasource.Raw.OpeningHours)
		}
		places = append(places, GeocodedPlace{
			ExternalPlaceID: placeID,
			Name:            name,
			Lat:             p.Lat,
			Lng:             p.Lon,
			Categories:      p.Categories,
			OpeningHoursRaw: hours,
			Environment:     InferEnvironment(p.Categories, name),
			FreeOSM:         strings.EqualFold(strings.TrimSpace(p.Datasource.Raw.Fee), "no"),
		})
	}

	_ = cache.SetJSON(ctx, g.cache, cacheKey, places, g.ttl)
	return places, nil
}

type routeMatrixRequest struct {
	Mode    string                `json:"mode"`
	Sources []routeMatrixLocation `json:"sources"`
	Targets []routeMatrixLocation `json:"targets"`
}

type routeMatrixLocation struct {
	Location [2]float64 `json:"location"`
}

type routeMatrixResponse struct {
	SourcesToTargets [][]struct {
		Distance    float64 `json:"distance"`
		Time        float64 `json:"time"`
		SourceIndex int     `json:"source_index"`
		TargetIndex int     `json:"target_index"`
	} `json:"sources_to_targets"`
}

// GetRouteMatrix scores candidate travel times from sources to targets, applying the 1.35x rain buffer when isRaining is true.
func (g *GeoapifyClient) GetRouteMatrix(ctx context.Context, sources, targets []Coordinate, isRaining bool) ([][]MatrixCell, error) {
	if g.apiKey == "" {
		return nil, ErrGeoapifyNotConfigured
	}
	if len(sources) == 0 || len(targets) == 0 {
		return nil, nil
	}

	reqBody := routeMatrixRequest{
		Mode:    "drive",
		Sources: toMatrixLocations(sources),
		Targets: toMatrixLocations(targets),
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	u, err := url.Parse(g.baseURL + "/v1/routematrix")
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("apiKey", g.apiKey)
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := g.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("geoapify route matrix returned HTTP %d", resp.StatusCode)
	}

	var raw routeMatrixResponse
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("decode geoapify route matrix: %w", err)
	}

	out := make([][]MatrixCell, len(raw.SourcesToTargets))
	for i, row := range raw.SourcesToTargets {
		out[i] = make([]MatrixCell, len(row))
		for j, cell := range row {
			buffered, mins := applyRainBuffer(cell.Time, isRaining)
			out[i][j] = MatrixCell{
				SourceIndex:     cell.SourceIndex,
				TargetIndex:     cell.TargetIndex,
				DistanceMeters:  cell.Distance,
				RawSeconds:      cell.Time,
				BufferedSeconds: buffered,
				DurationMins:    mins,
				RainBuffered:    isRaining,
			}
		}
	}
	return out, nil
}

type geoapifyRoutingResponse struct {
	Features []struct {
		Properties struct {
			Distance float64 `json:"distance"`
			Time     float64 `json:"time"`
		} `json:"properties"`
	} `json:"features"`
}

// GetRoute fetches a GeoJSON FeatureCollection route polyline for MapLibre GL from Geoapify Routing (/v1/routing).
func (g *GeoapifyClient) GetRoute(ctx context.Context, waypoints []Coordinate, isRaining bool) (RouteResult, error) {
	if g.apiKey == "" {
		return RouteResult{}, ErrGeoapifyNotConfigured
	}
	if len(waypoints) < 2 {
		return RouteResult{}, fmt.Errorf("at least 2 waypoints are required")
	}

	parts := make([]string, len(waypoints))
	for i, wp := range waypoints {
		parts[i] = fmt.Sprintf("%.6f,%.6f", wp.Lat, wp.Lng)
	}

	u, err := url.Parse(g.baseURL + "/v1/routing")
	if err != nil {
		return RouteResult{}, err
	}
	q := u.Query()
	q.Set("waypoints", strings.Join(parts, "|"))
	q.Set("mode", "drive")
	q.Set("format", "geojson")
	q.Set("apiKey", g.apiKey)
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return RouteResult{}, err
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return RouteResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return RouteResult{}, fmt.Errorf("geoapify routing returned HTTP %d", resp.StatusCode)
	}

	var rawBytes bytes.Buffer
	if _, err := rawBytes.ReadFrom(resp.Body); err != nil {
		return RouteResult{}, fmt.Errorf("read geoapify routing: %w", err)
	}

	var parsed geoapifyRoutingResponse
	if err := json.Unmarshal(rawBytes.Bytes(), &parsed); err != nil {
		return RouteResult{}, fmt.Errorf("decode geoapify routing: %w", err)
	}

	var dist, rawSecs float64
	if len(parsed.Features) > 0 {
		dist = parsed.Features[0].Properties.Distance
		rawSecs = parsed.Features[0].Properties.Time
	}
	buffered, mins := applyRainBuffer(rawSecs, isRaining)

	return RouteResult{
		GeoJSON:         json.RawMessage(rawBytes.Bytes()),
		DistanceMeters:  dist,
		RawSeconds:      rawSecs,
		BufferedSeconds: buffered,
		DurationMins:    mins,
		RainBuffered:    isRaining,
	}, nil
}

// FetchRescueBundle fans out weather, indoor places, route matrix, and opening-hours checks concurrently via errgroup.
func FetchRescueBundle(
	ctx context.Context,
	weather WeatherProvider,
	geo *GeoapifyClient,
	origin Coordinate,
	scheduledArrival time.Time,
	stayDuration time.Duration,
	isRaining bool,
	callTimeout time.Duration,
) (RescueBundle, error) {
	if callTimeout <= 0 {
		callTimeout = defaultCallTimeout
	}

	var (
		forecast WeatherForecast
		places   []GeocodedPlace
	)

	g, gCtx := errgroup.WithContext(ctx)

	g.Go(func() error {
		cCtx, cancel := context.WithTimeout(gCtx, callTimeout)
		defer cancel()
		f, err := weather.GetForecast(cCtx, origin.Lat, origin.Lng)
		if err != nil {
			return fmt.Errorf("weather: %w", err)
		}
		forecast = f
		return nil
	})

	g.Go(func() error {
		cCtx, cancel := context.WithTimeout(gCtx, callTimeout)
		defer cancel()
		p, err := geo.SearchIndoorVenues(cCtx, origin.Lat, origin.Lng, defaultRadiusMeters, defaultPlacesLimit)
		if err != nil {
			return fmt.Errorf("places: %w", err)
		}
		places = p
		return nil
	})

	if err := g.Wait(); err != nil {
		return RescueBundle{}, err
	}

	targets := make([]Coordinate, len(places))
	for i, p := range places {
		targets[i] = Coordinate{Lat: p.Lat, Lng: p.Lng}
	}

	var matrixRow []MatrixCell
	if len(targets) > 0 {
		mCtx, cancel := context.WithTimeout(ctx, callTimeout)
		defer cancel()
		matrix, err := geo.GetRouteMatrix(mCtx, []Coordinate{origin}, targets, isRaining)
		if err != nil {
			return RescueBundle{}, fmt.Errorf("route matrix: %w", err)
		}
		if len(matrix) > 0 {
			matrixRow = matrix[0]
		}
	}

	candidates := make([]CandidateVenue, len(places))
	hg, _ := errgroup.WithContext(ctx)
	for i, p := range places {
		idx := i
		place := p
		hg.Go(func() error {
			var cell *MatrixCell
			var delay time.Duration
			if idx < len(matrixRow) {
				c := matrixRow[idx]
				cell = &c
				if isRaining && c.BufferedSeconds > c.RawSeconds {
					delay = time.Duration(math.Round(c.BufferedSeconds-c.RawSeconds)) * time.Second
				}
			}
			candidates[idx] = CandidateVenue{
				Place:       place,
				Matrix:      cell,
				HoursStatus: CheckOpeningHours(place.OpeningHoursRaw, scheduledArrival, stayDuration, delay),
			}
			return nil
		})
	}
	_ = hg.Wait()

	return RescueBundle{
		Weather:    forecast,
		Candidates: candidates,
	}, nil
}

func toMatrixLocations(coords []Coordinate) []routeMatrixLocation {
	locs := make([]routeMatrixLocation, len(coords))
	for i, c := range coords {
		locs[i] = routeMatrixLocation{Location: [2]float64{c.Lng, c.Lat}}
	}
	return locs
}

func applyRainBuffer(rawSeconds float64, isRaining bool) (float64, int) {
	buffered := rawSeconds
	if isRaining {
		buffered = rawSeconds * RainBufferMultiplier
	}
	mins := int(math.Ceil(buffered / 60.0))
	return buffered, mins
}
