package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/atharvasrivas/tripmate/backend/internal/agent"
	"github.com/atharvasrivas/tripmate/backend/internal/auth"
	"github.com/atharvasrivas/tripmate/backend/internal/config"
	"github.com/atharvasrivas/tripmate/backend/internal/realtime"
	"github.com/atharvasrivas/tripmate/backend/internal/rescue"
	"github.com/atharvasrivas/tripmate/backend/internal/sentinel"
	"github.com/atharvasrivas/tripmate/backend/internal/trips"
)

type stubVerifier struct {
	id  auth.Identity
	err error
}

func (s stubVerifier) Verify(_ string) (auth.Identity, error) {
	if s.err != nil {
		return auth.Identity{}, s.err
	}
	return s.id, nil
}

func TestHealthEndpointIsDBFree(t *testing.T) {
	cfg := config.Config{
		Port:           "8080",
		FrontendOrigin: "http://localhost:3000",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := newRouter(cfg, logger, nil, nil, nil, nil, nil, nil)

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", rec.Code)
	}

	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode JSON response: %v", err)
	}
	if body["status"] != "ok" {
		t.Errorf("expected status ok, got %q", body["status"])
	}
	if body["service"] != "tripmate-backend" {
		t.Errorf("expected service tripmate-backend, got %q", body["service"])
	}
}

func TestCORSAllowsConfiguredOrigin(t *testing.T) {
	cfg := config.Config{
		Port:           "8080",
		FrontendOrigin: "https://tripmate.vercel.app",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := newRouter(cfg, logger, nil, nil, nil, nil, nil, nil)

	req := httptest.NewRequest(http.MethodOptions, "/health", nil)
	req.Header.Set("Origin", "https://tripmate.vercel.app")
	req.Header.Set("Access-Control-Request-Method", "GET")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://tripmate.vercel.app" {
		t.Errorf("expected CORS origin https://tripmate.vercel.app, got %q", got)
	}
}

func TestAPIMeProtectedRoute(t *testing.T) {
	cfg := config.Config{
		Port:           "8080",
		FrontendOrigin: "http://localhost:3000",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("valid token returns authenticated user", func(t *testing.T) {
		handler := newRouter(cfg, logger, stubVerifier{
			id: auth.Identity{UserID: "usr_42", Email: "atharva@example.com", Name: "Atharva"},
		}, nil, nil, nil, nil, nil)

		req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
		req.Header.Set("Authorization", "Bearer valid-token")
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d (%s)", rec.Code, rec.Body.String())
		}
		var got auth.Identity
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if got.UserID != "usr_42" {
			t.Errorf("expected usr_42, got %q", got.UserID)
		}
	})

	t.Run("invalid token returns 401", func(t *testing.T) {
		handler := newRouter(cfg, logger, stubVerifier{err: errors.New("bad token")}, nil, nil, nil, nil, nil)

		req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
		req.Header.Set("Authorization", "Bearer bad-token")
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Errorf("expected 401, got %d", rec.Code)
		}
	})

	t.Run("trips route returns 503 when database is unconfigured", func(t *testing.T) {
		handler := newRouter(cfg, logger, stubVerifier{
			id: auth.Identity{UserID: "usr_42"},
		}, nil, nil, nil, nil, nil)

		req := httptest.NewRequest(http.MethodGet, "/api/trips", nil)
		req.Header.Set("Authorization", "Bearer valid-token")
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("expected 503, got %d (%s)", rec.Code, rec.Body.String())
		}
	})
}

type noopTripsStore struct{ trips.Store }

func (noopTripsStore) ListTripsByUser(_ context.Context, _ string) ([]trips.TripDTO, error) {
	return []trips.TripDTO{}, nil
}

func TestRouterMountsTripsAndImportTogether(t *testing.T) {
	cfg := config.Config{
		Port:           "8080",
		FrontendOrigin: "http://localhost:3000",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	tripHandler := trips.NewHandler(noopTripsStore{}, nil, logger)
	importer := agent.NewImporter(nil, nil, nil, logger)
	sseHandler := realtime.NewHandler(realtime.NewHub(), nil, logger)
	rescueEngine := rescue.NewEngine(nil, nil, nil, "", logger)
	rescueHandler := rescue.NewHandler(rescueEngine, noopTripsStore{}, nil, nil, nil, logger)
	sentinelWatcher := sentinel.NewWatcher(nil, rescueEngine, noopTripsStore{}, nil, nil, nil, logger)
	sentinelHandler := sentinel.NewHandler(sentinelWatcher, noopTripsStore{}, nil, logger)

	handler := newRouter(cfg, logger, stubVerifier{
		id: auth.Identity{UserID: "usr_42"},
	}, tripHandler, importer, sseHandler, rescueHandler, sentinelHandler)

	// Verify GET /api/trips reaches trips.Handler.
	reqList := httptest.NewRequest(http.MethodGet, "/api/trips", nil)
	reqList.Header.Set("Authorization", "Bearer valid-token")
	recList := httptest.NewRecorder()
	handler.ServeHTTP(recList, reqList)
	if recList.Code != http.StatusOK {
		t.Fatalf("expected GET /api/trips -> 200, got %d (%s)", recList.Code, recList.Body.String())
	}

	// Verify POST /api/trips/import reaches agent.Importer (returns 503 because keys are nil, NOT 405 Method Not Allowed).
	reqImport := httptest.NewRequest(http.MethodPost, "/api/trips/import", bytes.NewBufferString(`{"rawText":"Ubud"}`))
	reqImport.Header.Set("Authorization", "Bearer valid-token")
	recImport := httptest.NewRecorder()
	handler.ServeHTTP(recImport, reqImport)
	if recImport.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected POST /api/trips/import -> 503 (reached importer), got %d (%s)", recImport.Code, recImport.Body.String())
	}

	// Verify GET /api/trips/{tripId}/events reaches realtime.Handler (returns 503 because membership lookup is nil, NOT 404).
	reqSSE := httptest.NewRequest(http.MethodGet, "/api/trips/11111111-1111-1111-1111-111111111111/events", nil)
	reqSSE.Header.Set("Authorization", "Bearer valid-token")
	recSSE := httptest.NewRecorder()
	handler.ServeHTTP(recSSE, reqSSE)
	if recSSE.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected GET /api/trips/{tripId}/events -> 503 (reached SSE handler), got %d (%s)", recSSE.Code, recSSE.Body.String())
	}

	// Verify POST /api/trips/{tripId}/rescue reaches rescue.Handler (returns 503 because membership lookup is nil, NOT 404/405).
	reqRescue := httptest.NewRequest(http.MethodPost, "/api/trips/11111111-1111-1111-1111-111111111111/rescue", bytes.NewBufferString(`{}`))
	reqRescue.Header.Set("Authorization", "Bearer valid-token")
	recRescue := httptest.NewRecorder()
	handler.ServeHTTP(recRescue, reqRescue)
	if recRescue.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected POST /api/trips/{tripId}/rescue -> 503 (reached rescue handler), got %d (%s)", recRescue.Code, recRescue.Body.String())
	}

	// Verify POST /api/trips/{tripId}/rescue/apply reaches rescue.Handler (returns 503 because membership lookup is nil, NOT 404/405).
	reqApply := httptest.NewRequest(http.MethodPost, "/api/trips/11111111-1111-1111-1111-111111111111/rescue/apply", bytes.NewBufferString(`{}`))
	reqApply.Header.Set("Authorization", "Bearer valid-token")
	recApply := httptest.NewRecorder()
	handler.ServeHTTP(recApply, reqApply)
	if recApply.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected POST /api/trips/{tripId}/rescue/apply -> 503 (reached rescue apply handler), got %d (%s)", recApply.Code, recApply.Body.String())
	}

	// Verify POST /api/trips/{tripId}/sentinel/check reaches sentinel.Handler (returns 503 because membership lookup is nil, NOT 404/405).
	reqSentinel := httptest.NewRequest(http.MethodPost, "/api/trips/11111111-1111-1111-1111-111111111111/sentinel/check", bytes.NewBufferString(`{"simulateRain":true}`))
	reqSentinel.Header.Set("Authorization", "Bearer valid-token")
	recSentinel := httptest.NewRecorder()
	handler.ServeHTTP(recSentinel, reqSentinel)
	if recSentinel.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected POST /api/trips/{tripId}/sentinel/check -> 503 (reached sentinel handler), got %d (%s)", recSentinel.Code, recSentinel.Body.String())
	}

	// Verify GET /api/trips/{tripId}/sentinel/rescue reaches sentinel.Handler (returns 503 because membership lookup is nil, NOT 404/405).
	reqSentinelRescue := httptest.NewRequest(http.MethodGet, "/api/trips/11111111-1111-1111-1111-111111111111/sentinel/rescue", nil)
	reqSentinelRescue.Header.Set("Authorization", "Bearer valid-token")
	recSentinelRescue := httptest.NewRecorder()
	handler.ServeHTTP(recSentinelRescue, reqSentinelRescue)
	if recSentinelRescue.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected GET /api/trips/{tripId}/sentinel/rescue -> 503 (reached sentinel rescue handler), got %d (%s)", recSentinelRescue.Code, recSentinelRescue.Body.String())
	}
}
