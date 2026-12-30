package config

import (
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("PORT", "")
	t.Setenv("FRONTEND_ORIGIN", "")
	t.Setenv("SENTINEL_INTERVAL", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("expected default config to load, got error: %v", err)
	}
	if cfg.Port != "8080" {
		t.Errorf("expected default port 8080, got %q", cfg.Port)
	}
	if cfg.FrontendOrigin != "http://localhost:3000" {
		t.Errorf("expected default frontend origin, got %q", cfg.FrontendOrigin)
	}
	if cfg.SentinelInterval != 15*time.Minute {
		t.Errorf("expected default sentinel interval 15m, got %v", cfg.SentinelInterval)
	}
}

func TestLoadCustomValues(t *testing.T) {
	t.Setenv("PORT", "9090")
	t.Setenv("FRONTEND_ORIGIN", "https://tripmate.vercel.app/")
	t.Setenv("SENTINEL_INTERVAL", "5m")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("expected custom config to load, got error: %v", err)
	}
	if cfg.Port != "9090" {
		t.Errorf("expected port 9090, got %q", cfg.Port)
	}
	if cfg.FrontendOrigin != "https://tripmate.vercel.app" {
		t.Errorf("expected trailing slash trimmed, got %q", cfg.FrontendOrigin)
	}
	if cfg.SentinelInterval != 5*time.Minute {
		t.Errorf("expected sentinel interval 5m, got %v", cfg.SentinelInterval)
	}
}

func TestLoadInvalidSentinelInterval(t *testing.T) {
	t.Setenv("SENTINEL_INTERVAL", "not-a-duration")

	if _, err := Load(); err == nil {
		t.Fatal("expected error for invalid SENTINEL_INTERVAL, got nil")
	}
}
