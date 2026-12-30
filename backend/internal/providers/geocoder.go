package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const defaultGeoapifyBaseURL = "https://api.geoapify.com"

var (
	// ErrGeoapifyNotConfigured indicates GEOAPIFY_API_KEY is missing.
	ErrGeoapifyNotConfigured = errors.New("geoapify API key is not configured")
	// ErrPlaceNotFound indicates no geocoded match was found for a query.
	ErrPlaceNotFound = errors.New("place not found")
)

// GeocodedPlace represents a verified place returned by Geoapify Geocoding or Places API.
type GeocodedPlace struct {
	ExternalPlaceID string
	Name            string
	Lat             float64
	Lng             float64
	Categories      []string
	OpeningHoursRaw string
	Environment     string // "outdoor" or "category_inferred_indoor"
	FreeOSM         bool
}

// Geocoder abstracts place geocoding and destination POI lookup for the importer.
type Geocoder interface {
	GeocodePlace(ctx context.Context, query, cityBias string) (GeocodedPlace, error)
	SearchCityPOIs(ctx context.Context, lat, lng float64, vibe string, limit int) ([]GeocodedPlace, error)
}

// GeoapifyGeocoder calls Geoapify Geocoding (/v1/geocode/search) and Places (/v2/places).
type GeoapifyGeocoder struct {
	apiKey  string
	baseURL string
	client  *http.Client
}

// NewGeoapifyGeocoder creates a Geoapify geocoder/POI client.
func NewGeoapifyGeocoder(apiKey string) *GeoapifyGeocoder {
	return &GeoapifyGeocoder{
		apiKey:  strings.TrimSpace(apiKey),
		baseURL: defaultGeoapifyBaseURL,
		client:  &http.Client{Timeout: 10 * time.Second},
	}
}

// NewGeoapifyGeocoderWithBaseURL allows overriding the base URL in tests.
func NewGeoapifyGeocoderWithBaseURL(apiKey, baseURL string, client *http.Client) *GeoapifyGeocoder {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &GeoapifyGeocoder{
		apiKey:  strings.TrimSpace(apiKey),
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		client:  client,
	}
}

type geoapifyFeatureCollection struct {
	Features []struct {
		Properties struct {
			PlaceID      string   `json:"place_id"`
			Name         string   `json:"name"`
			Formatted    string   `json:"formatted"`
			Lat          float64  `json:"lat"`
			Lon          float64  `json:"lon"`
			Categories   []string `json:"categories"`
			OpeningHours string   `json:"opening_hours"`
			Datasource   struct {
				Raw struct {
					OpeningHours string `json:"opening_hours"`
					Fee          string `json:"fee"`
				} `json:"raw"`
			} `json:"datasource"`
		} `json:"properties"`
	} `json:"features"`
}

// GeocodePlace resolves a free-text place name (optionally biased with a city name) into coordinates and metadata.
func (g *GeoapifyGeocoder) GeocodePlace(ctx context.Context, query, cityBias string) (GeocodedPlace, error) {
	if g.apiKey == "" {
		return GeocodedPlace{}, ErrGeoapifyNotConfigured
	}
	text := strings.TrimSpace(query)
	if text == "" {
		return GeocodedPlace{}, ErrPlaceNotFound
	}
	if bias := strings.TrimSpace(cityBias); bias != "" && !strings.Contains(strings.ToLower(text), strings.ToLower(bias)) {
		text = text + ", " + bias
	}

	u, err := url.Parse(g.baseURL + "/v1/geocode/search")
	if err != nil {
		return GeocodedPlace{}, err
	}
	q := u.Query()
	q.Set("text", text)
	q.Set("limit", "1")
	q.Set("apiKey", g.apiKey)
	u.RawQuery = q.Encode()

	fc, err := g.doGet(ctx, u.String())
	if err != nil {
		return GeocodedPlace{}, err
	}
	if len(fc.Features) == 0 {
		return GeocodedPlace{}, ErrPlaceNotFound
	}

	p := fc.Features[0].Properties
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = strings.TrimSpace(p.Formatted)
	}
	if name == "" {
		name = strings.TrimSpace(query)
	}
	hours := strings.TrimSpace(p.OpeningHours)
	if hours == "" {
		hours = strings.TrimSpace(p.Datasource.Raw.OpeningHours)
	}

	return GeocodedPlace{
		ExternalPlaceID: strings.TrimSpace(p.PlaceID),
		Name:            name,
		Lat:             p.Lat,
		Lng:             p.Lon,
		Categories:      p.Categories,
		OpeningHoursRaw: hours,
		Environment:     InferEnvironment(p.Categories, name),
		FreeOSM:         strings.EqualFold(strings.TrimSpace(p.Datasource.Raw.Fee), "no"),
	}, nil
}

// SearchCityPOIs fetches verified points of interest around a destination city center.
func (g *GeoapifyGeocoder) SearchCityPOIs(ctx context.Context, lat, lng float64, vibe string, limit int) ([]GeocodedPlace, error) {
	if g.apiKey == "" {
		return nil, ErrGeoapifyNotConfigured
	}
	if limit <= 0 || limit > 30 {
		limit = 15
	}

	categories := categoriesForVibe(vibe)
	u, err := url.Parse(g.baseURL + "/v2/places")
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("categories", categories)
	q.Set("filter", fmt.Sprintf("circle:%.6f,%.6f,12000", lng, lat))
	q.Set("limit", fmt.Sprintf("%d", limit))
	q.Set("apiKey", g.apiKey)
	u.RawQuery = q.Encode()

	fc, err := g.doGet(ctx, u.String())
	if err != nil {
		return nil, err
	}

	places := make([]GeocodedPlace, 0, len(fc.Features))
	for _, f := range fc.Features {
		p := f.Properties
		name := strings.TrimSpace(p.Name)
		if name == "" || strings.TrimSpace(p.PlaceID) == "" {
			continue
		}
		hours := strings.TrimSpace(p.OpeningHours)
		if hours == "" {
			hours = strings.TrimSpace(p.Datasource.Raw.OpeningHours)
		}
		places = append(places, GeocodedPlace{
			ExternalPlaceID: strings.TrimSpace(p.PlaceID),
			Name:            name,
			Lat:             p.Lat,
			Lng:             p.Lon,
			Categories:      p.Categories,
			OpeningHoursRaw: hours,
			Environment:     InferEnvironment(p.Categories, name),
			FreeOSM:         strings.EqualFold(strings.TrimSpace(p.Datasource.Raw.Fee), "no"),
		})
	}
	return places, nil
}

func (g *GeoapifyGeocoder) doGet(ctx context.Context, endpoint string) (geoapifyFeatureCollection, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return geoapifyFeatureCollection{}, err
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return geoapifyFeatureCollection{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return geoapifyFeatureCollection{}, fmt.Errorf("geoapify returned HTTP %d", resp.StatusCode)
	}

	var fc geoapifyFeatureCollection
	if err := json.NewDecoder(resp.Body).Decode(&fc); err != nil {
		return geoapifyFeatureCollection{}, fmt.Errorf("decode geoapify response: %w", err)
	}
	return fc, nil
}

// InferEnvironment deterministically classifies a venue as outdoor or category_inferred_indoor.
func InferEnvironment(categories []string, name string) string {
	indoorPrefixes := []string{
		"entertainment.museum",
		"entertainment.culture",
		"entertainment.cinema",
		"catering.cafe",
		"catering.restaurant",
		"commercial.shopping_mall",
		"commercial.art",
		"accommodation.hotel",
		"service.beauty.spa",
	}
	for _, cat := range categories {
		lower := strings.ToLower(cat)
		for _, prefix := range indoorPrefixes {
			if strings.HasPrefix(lower, prefix) {
				return "category_inferred_indoor"
			}
		}
	}

	lowerName := strings.ToLower(name)
	for _, kw := range []string{"museum", "gallery", "mall", "cafe", "coffee", "roastery", "restaurant", "spa", "studio", "hotel"} {
		if strings.Contains(lowerName, kw) {
			return "category_inferred_indoor"
		}
	}
	return "outdoor"
}

func categoriesForVibe(vibe string) string {
	lower := strings.ToLower(strings.TrimSpace(vibe))
	switch {
	case strings.Contains(lower, "food") || strings.Contains(lower, "cafe"):
		return "catering.restaurant,catering.cafe,tourism.sights,entertainment.museum"
	case strings.Contains(lower, "chill") || strings.Contains(lower, "relax") || strings.Contains(lower, "indoor"):
		return "entertainment.museum,catering.cafe,service.beauty.spa,commercial.shopping_mall,tourism.sights"
	default:
		return "tourism.sights,entertainment.museum,catering.cafe,catering.restaurant,leisure.park"
	}
}
