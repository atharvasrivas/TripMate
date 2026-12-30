package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/atharvasrivas/tripmate/backend/internal/config"
)

func TestHealthEndpointIsDBFree(t *testing.T) {
	cfg := config.Config{
		Port:           "8080",
		FrontendOrigin: "http://localhost:3000",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := newRouter(cfg, logger)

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
	handler := newRouter(cfg, logger)

	req := httptest.NewRequest(http.MethodOptions, "/health", nil)
	req.Header.Set("Origin", "https://tripmate.vercel.app")
	req.Header.Set("Access-Control-Request-Method", "GET")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://tripmate.vercel.app" {
		t.Errorf("expected CORS origin https://tripmate.vercel.app, got %q", got)
	}
}
