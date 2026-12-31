package middleware

import (
	"encoding/json"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atharvasrivas/tripmate/backend/internal/auth"
)

type bucket struct {
	tokens   float64
	lastSeen time.Time
}

// RateLimiter enforces a thread-safe per-user (or per-IP fallback) token-bucket ceiling.
type RateLimiter struct {
	mu          sync.Mutex
	capacity    float64
	refillPerNs float64
	buckets     map[string]*bucket
	now         func() time.Time
}

// NewRateLimiter creates a RateLimiter allowing requestsPerMin requests per minute per identity.
// Passing requestsPerMin <= 0 creates a no-op limiter that allows all requests.
func NewRateLimiter(requestsPerMin int) *RateLimiter {
	if requestsPerMin <= 0 {
		return &RateLimiter{}
	}
	capFloat := float64(requestsPerMin)
	return &RateLimiter{
		capacity:    capFloat,
		refillPerNs: capFloat / float64(time.Minute),
		buckets:     make(map[string]*bucket),
		now:         time.Now,
	}
}

// Allow consumes one token for key and returns (allowed, retryAfterSeconds).
func (rl *RateLimiter) Allow(key string) (bool, int) {
	if rl == nil || rl.capacity <= 0 {
		return true, 0
	}

	now := rl.now()
	rl.mu.Lock()
	defer rl.mu.Unlock()

	// Lazy cleanup to keep memory bounded on long-running servers.
	if len(rl.buckets) > 2048 {
		cutoff := now.Add(-15 * time.Minute)
		for k, b := range rl.buckets {
			if b.lastSeen.Before(cutoff) {
				delete(rl.buckets, k)
			}
		}
	}

	b, ok := rl.buckets[key]
	if !ok {
		rl.buckets[key] = &bucket{
			tokens:   rl.capacity - 1,
			lastSeen: now,
		}
		return true, 0
	}

	elapsed := now.Sub(b.lastSeen)
	if elapsed > 0 {
		b.tokens = math.Min(rl.capacity, b.tokens+float64(elapsed)*rl.refillPerNs)
		b.lastSeen = now
	}

	if b.tokens >= 1 {
		b.tokens -= 1
		return true, 0
	}

	missing := 1.0 - b.tokens
	waitNs := missing / rl.refillPerNs
	retrySecs := int(math.Ceil(waitNs / float64(time.Second)))
	if retrySecs < 1 {
		retrySecs = 1
	}
	return false, retrySecs
}

// Middleware wraps an http.HandlerFunc with per-user (or per-IP) rate limiting.
func (rl *RateLimiter) Middleware(next http.HandlerFunc) http.HandlerFunc {
	if rl == nil || rl.capacity <= 0 {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		key := clientKey(r)
		allowed, retryAfter := rl.Allow(key)
		if !allowed {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":             "rate limit exceeded; please retry shortly",
				"retryAfterSeconds": retryAfter,
			})
			return
		}
		next(w, r)
	}
}

func clientKey(r *http.Request) string {
	if userID, ok := auth.UserIDFromContext(r.Context()); ok && strings.TrimSpace(userID) != "" {
		return "user:" + userID
	}
	if host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr)); err == nil && host != "" {
		return "ip:" + host
	}
	return "ip:" + strings.TrimSpace(r.RemoteAddr)
}
