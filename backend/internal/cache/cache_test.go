package cache

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestMemoryCacheTTLAndIsolation(t *testing.T) {
	now := time.Date(2027, 1, 16, 9, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	c := NewMemoryCacheWithClock(clock)
	ctx := context.Background()

	payload := []byte(`{"temp":28.5}`)
	if err := c.Set(ctx, "weather:1", payload, WeatherTTL); err != nil {
		t.Fatalf("Set failed: %v", err)
	}
	// Mutating caller slice must not affect stored value.
	payload[0] = 'X'

	got, ok, err := c.Get(ctx, "weather:1")
	if err != nil || !ok {
		t.Fatalf("expected cache hit, got ok=%v err=%v", ok, err)
	}
	if string(got) != `{"temp":28.5}` {
		t.Fatalf("unexpected cached value: %q", string(got))
	}

	advance(29 * time.Minute)
	if _, ok, err := c.Get(ctx, "weather:1"); err != nil || !ok {
		t.Fatalf("expected hit before TTL expiry, got ok=%v err=%v", ok, err)
	}

	advance(1 * time.Minute)
	if _, ok, err := c.Get(ctx, "weather:1"); err != nil || ok {
		t.Fatalf("expected miss after TTL expiry, got ok=%v err=%v", ok, err)
	}
}

func TestMemoryCacheJSONAndConcurrentAccess(t *testing.T) {
	type sample struct {
		Name string `json:"name"`
	}

	c := NewMemoryCache()
	ctx := context.Background()

	if err := SetJSON(ctx, c, "place:1", sample{Name: "Ubud Museum"}, PlacesTTL); err != nil {
		t.Fatalf("SetJSON failed: %v", err)
	}
	got, ok, err := GetJSON[sample](ctx, c, "place:1")
	if err != nil || !ok || got.Name != "Ubud Museum" {
		t.Fatalf("unexpected GetJSON result: %+v ok=%v err=%v", got, ok, err)
	}

	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			key := fmt.Sprintf("k:%d", idx%5)
			_ = c.Set(ctx, key, []byte("val"), time.Minute)
			_, _, _ = c.Get(ctx, key)
			_ = c.Delete(ctx, key)
		}(i)
	}
	wg.Wait()
	_ = c.Prune()
	_ = c.Close()
}

func TestNewDefaultsToMemoryAndRejectsBadRedisURL(t *testing.T) {
	ctx := context.Background()
	c, err := New(ctx, "")
	if err != nil {
		t.Fatalf("expected memory cache without error, got %v", err)
	}
	if _, ok := c.(*MemoryCache); !ok {
		t.Fatalf("expected *MemoryCache, got %T", c)
	}
	_ = c.Close()

	if _, err := New(ctx, "not-a-valid-url://"); err == nil {
		t.Fatal("expected error for invalid REDIS_URL")
	}
}
