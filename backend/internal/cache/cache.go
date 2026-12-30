package cache

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"time"
)

const (
	WeatherTTL = 30 * time.Minute
	PlacesTTL  = 6 * time.Hour
)

// Cache defines a byte-level key-value store with per-entry TTL expiration.
type Cache interface {
	Get(ctx context.Context, key string) ([]byte, bool, error)
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error
	Delete(ctx context.Context, key string) error
	Close() error
}

// NewFromEnv returns a Redis-backed cache when REDIS_URL is set, or an in-memory TTL cache otherwise.
func NewFromEnv(ctx context.Context) (Cache, error) {
	return New(ctx, os.Getenv("REDIS_URL"))
}

// New returns a Redis-backed cache when redisURL is non-empty, or an in-memory TTL cache otherwise.
func New(ctx context.Context, redisURL string) (Cache, error) {
	if trimmed := strings.TrimSpace(redisURL); trimmed != "" {
		return NewRedisCache(ctx, trimmed)
	}
	return NewMemoryCache(), nil
}

// GetJSON retrieves and unmarshals a JSON-encoded value from the cache.
func GetJSON[T any](ctx context.Context, c Cache, key string) (T, bool, error) {
	var zero T
	if c == nil {
		return zero, false, nil
	}
	raw, ok, err := c.Get(ctx, key)
	if err != nil || !ok {
		return zero, false, err
	}
	var val T
	if err := json.Unmarshal(raw, &val); err != nil {
		return zero, false, err
	}
	return val, true, nil
}

// SetJSON marshals a value as JSON and stores it in the cache with the given TTL.
func SetJSON(ctx context.Context, c Cache, key string, value any, ttl time.Duration) error {
	if c == nil {
		return nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return c.Set(ctx, key, raw, ttl)
}
