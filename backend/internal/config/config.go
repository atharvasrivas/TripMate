package config

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// Config holds runtime settings loaded from environment variables.
type Config struct {
	Port             string
	FrontendOrigin   string
	DatabaseURL      string
	JWKSURL          string
	JWTIssuer        string
	JWTAudience      string
	GeminiAPIKey     string
	GeoapifyAPIKey   string
	SentinelInterval time.Duration
}

// Load reads configuration from the environment with safe local defaults.
func Load() (Config, error) {
	sentinelStr := getEnv("SENTINEL_INTERVAL", "15m")
	sentinelInterval, err := time.ParseDuration(sentinelStr)
	if err != nil || sentinelInterval <= 0 {
		return Config{}, fmt.Errorf("invalid SENTINEL_INTERVAL %q: must be a positive duration", sentinelStr)
	}

	return Config{
		Port:             getEnv("PORT", "8080"),
		FrontendOrigin:   strings.TrimRight(getEnv("FRONTEND_ORIGIN", "http://localhost:3000"), "/"),
		DatabaseURL:      strings.TrimSpace(os.Getenv("DATABASE_URL")),
		JWKSURL:          strings.TrimSpace(getEnv("JWKS_URL", "http://localhost:3000/api/auth/jwks")),
		JWTIssuer:        strings.TrimSpace(getEnv("JWT_ISSUER", "http://localhost:3000")),
		JWTAudience:      strings.TrimSpace(getEnv("JWT_AUDIENCE", "http://localhost:3000")),
		GeminiAPIKey:     strings.TrimSpace(os.Getenv("GEMINI_API_KEY")),
		GeoapifyAPIKey:   strings.TrimSpace(os.Getenv("GEOAPIFY_API_KEY")),
		SentinelInterval: sentinelInterval,
	}, nil
}

func getEnv(key, fallback string) string {
	if val := strings.TrimSpace(os.Getenv(key)); val != "" {
		return val
	}
	return fallback
}
