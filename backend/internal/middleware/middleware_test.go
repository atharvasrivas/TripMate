package middleware

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atharvasrivas/tripmate/backend/internal/auth"
)

func TestRateLimiterEnforcesLimitRefillsAndIsolatesUsers(t *testing.T) {
	rl := NewRateLimiter(2)
	current := time.Date(2027, 1, 16, 10, 0, 0, 0, time.UTC)
	rl.now = func() time.Time { return current }

	handler := rl.Middleware(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	call := func(userID string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/trips/import", nil)
		req = req.WithContext(auth.WithIdentity(req.Context(), auth.Identity{UserID: userID}))
		rec := httptest.NewRecorder()
		handler(rec, req)
		return rec
	}

	// First 2 calls succeed for user A.
	if rec := call("usr_a"); rec.Code != http.StatusOK {
		t.Fatalf("call 1 = %d, want 200", rec.Code)
	}
	if rec := call("usr_a"); rec.Code != http.StatusOK {
		t.Fatalf("call 2 = %d, want 200", rec.Code)
	}

	// 3rd immediate call is rate-limited with 429 + Retry-After.
	rec3 := call("usr_a")
	if rec3.Code != http.StatusTooManyRequests {
		t.Fatalf("call 3 = %d, want 429", rec3.Code)
	}
	if rec3.Header().Get("Retry-After") == "" {
		t.Error("expected Retry-After header on 429 response")
	}

	// User B is unaffected (per-user isolation).
	if recB := call("usr_b"); recB.Code != http.StatusOK {
		t.Fatalf("user B call = %d, want 200", recB.Code)
	}

	// Advancing clock by 31 seconds refills 1 token for user A (2 req/min = 1 token / 30s).
	current = current.Add(31 * time.Second)
	if rec4 := call("usr_a"); rec4.Code != http.StatusOK {
		t.Fatalf("call after refill = %d, want 200", rec4.Code)
	}
}

func TestRateLimiterConcurrentSafety(t *testing.T) {
	rl := NewRateLimiter(50)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				_, _ = rl.Allow("user:concurrent")
			}
		}()
	}
	wg.Wait()
}

func TestRequestLoggerPreservesFlusherAndRedactsAuth(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))

	flushed := false
	inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		f, ok := w.(http.Flusher)
		if !ok {
			t.Fatal("RequestLogger broke http.Flusher compatibility needed by SSE")
		}
		w.WriteHeader(http.StatusAccepted)
		f.Flush()
		flushed = true
	})

	mw := RequestLogger(logger)(inner)
	req := httptest.NewRequest(http.MethodGet, "/api/trips/111/events", nil)
	req.Header.Set("Authorization", "Bearer super-secret-jwt-token")
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted || !flushed {
		t.Fatalf("expected 202 and flushed=true, got %d flushed=%v", rec.Code, flushed)
	}
	out := buf.String()
	if !strings.Contains(out, `"status":202`) || !strings.Contains(out, `"/api/trips/111/events"`) {
		t.Fatalf("expected structured log fields, got %s", out)
	}
	if strings.Contains(out, "super-secret-jwt-token") {
		t.Fatal("RequestLogger leaked Authorization header into logs!")
	}
}
