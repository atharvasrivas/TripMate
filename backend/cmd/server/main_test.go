package main

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/atharvasrivas/tripmate/backend/internal/auth"
	"github.com/atharvasrivas/tripmate/backend/internal/config"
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
	handler := newRouter(cfg, logger, nil, nil, nil)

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
	handler := newRouter(cfg, logger, nil, nil, nil)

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
		}, nil, nil)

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
		handler := newRouter(cfg, logger, stubVerifier{err: errors.New("bad token")}, nil, nil)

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
		}, nil, nil)

		req := httptest.NewRequest(http.MethodGet, "/api/trips", nil)
		req.Header.Set("Authorization", "Bearer valid-token")
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("expected 503, got %d (%s)", rec.Code, rec.Body.String())
		}
	})
}
