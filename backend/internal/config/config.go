package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds runtime settings loaded from environment variables.
type Config struct {
	Port               string
	FrontendOrigin     string
	AllowedOrigins     []string
	DatabaseURL        string
	JWKSURL            string
	JWTIssuer          string
	JWTAudience        string
	GeminiAPIKey       string
	GeminiImportModel  string
	GeminiRescueModel  string
	GeoapifyAPIKey     string
	SentinelInterval   time.Duration
	RescueFallbackPath string
	AIRateLimitPerMin  int
}

// Load reads configuration from the environment with safe local defaults.
func Load() (Config, error) {
	sentinelStr := getEnv("SENTINEL_INTERVAL", "15m")
	sentinelInterval, err := time.ParseDuration(sentinelStr)
	if err != nil || sentinelInterval <= 0 {
		return Config{}, fmt.Errorf("invalid SENTINEL_INTERVAL %q: must be a positive duration", sentinelStr)
	}

	aiRateLimitStr := getEnv("AI_RATE_LIMIT_PER_MIN", "10")
	aiRateLimit, err := strconv.Atoi(aiRateLimitStr)
	if err != nil || aiRateLimit < 0 {
		return Config{}, fmt.Errorf("invalid AI_RATE_LIMIT_PER_MIN %q: must be a non-negative integer", aiRateLimitStr)
	}

	rawOrigins := getEnv("FRONTEND_ORIGIN", "http://localhost:3000")
	allowedOrigins := parseAllowedOrigins(rawOrigins)
	primaryOrigin := "http://localhost:3000"
	if len(allowedOrigins) > 0 {
		primaryOrigin = allowedOrigins[0]
	}

	return Config{
		Port:               getEnv("PORT", "8080"),
		FrontendOrigin:     primaryOrigin,
		AllowedOrigins:     allowedOrigins,
		DatabaseURL:        strings.TrimSpace(os.Getenv("DATABASE_URL")),
		JWKSURL:            strings.TrimSpace(getEnv("JWKS_URL", "http://localhost:3000/api/auth/jwks")),
		JWTIssuer:          strings.TrimSpace(getEnv("JWT_ISSUER", "http://localhost:3000")),
		JWTAudience:        strings.TrimSpace(getEnv("JWT_AUDIENCE", "http://localhost:3000")),
		GeminiAPIKey:       strings.TrimSpace(os.Getenv("GEMINI_API_KEY")),
		GeminiImportModel:  getEnv("GEMINI_IMPORT_MODEL", "gemini-3.5-flash-lite"),
		GeminiRescueModel:  getEnv("GEMINI_RESCUE_MODEL", "gemini-3.8-flash"),
		GeoapifyAPIKey:     strings.TrimSpace(os.Getenv("GEOAPIFY_API_KEY")),
		SentinelInterval:   sentinelInterval,
		RescueFallbackPath: getEnv("RESCUE_FALLBACK_PATH", "data/ubud_30.json"),
		AIRateLimitPerMin:  aiRateLimit,
	}, nil
}

func parseAllowedOrigins(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimRight(strings.TrimSpace(p), "/"); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return []string{"http://localhost:3000"}
	}
	return out
}

func getEnv(key, fallback string) string {
	if val := strings.TrimSpace(os.Getenv(key)); val != "" {
		return val
	}
	return fallback
}
