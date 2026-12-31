package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/atharvasrivas/tripmate/backend/internal/agent"
	"github.com/atharvasrivas/tripmate/backend/internal/auth"
	"github.com/atharvasrivas/tripmate/backend/internal/cache"
	"github.com/atharvasrivas/tripmate/backend/internal/config"
	appmw "github.com/atharvasrivas/tripmate/backend/internal/middleware"
	"github.com/atharvasrivas/tripmate/backend/internal/providers"
	"github.com/atharvasrivas/tripmate/backend/internal/realtime"
	"github.com/atharvasrivas/tripmate/backend/internal/rescue"
	"github.com/atharvasrivas/tripmate/backend/internal/sentinel"
	"github.com/atharvasrivas/tripmate/backend/internal/trips"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
)

func main() {
	_ = godotenv.Load()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	cfg, err := config.Load()
	if err != nil {
		logger.Error("failed to load configuration", "error", err)
		os.Exit(1)
	}

	rootCtx, rootCancel := context.WithCancel(context.Background())
	defer rootCancel()

	var pool *pgxpool.Pool
	if cfg.DatabaseURL != "" {
		poolCtx, cancel := context.WithTimeout(rootCtx, 10*time.Second)
		pool, err = pgxpool.New(poolCtx, cfg.DatabaseURL)
		cancel()
		if err != nil {
			logger.Error("failed to initialize database pool", "error", err)
			os.Exit(1)
		}
		defer pool.Close()
		logger.Info("database pool configured")
	} else {
		logger.Warn("DATABASE_URL is not set; starting without database pool")
	}

	appCache, cacheErr := cache.NewFromEnv(rootCtx)
	if cacheErr != nil {
		logger.Warn("failed to initialize Redis cache; falling back to in-memory cache", "error", cacheErr)
		appCache = cache.NewMemoryCache()
	}
	defer func() {
		if err := appCache.Close(); err != nil {
			logger.Warn("failed to close cache", "error", err)
		}
	}()

	sseHub := realtime.NewHub()

	var tripHandler *trips.Handler
	var importer *agent.Importer
	var sseHandler *realtime.Handler
	var rescueHandler *rescue.Handler
	var sentinelHandler *sentinel.Handler
	if pool != nil {
		tripStore := trips.NewPGStore(pool)
		tripHandler = trips.NewHandler(tripStore, tripStore, logger).WithBroadcaster(sseHub)
		sseHandler = realtime.NewHandler(sseHub, tripStore, logger)

		var geminiGen agent.StructuredGenerator
		if cfg.GeminiAPIKey != "" {
			if gc, gErr := agent.NewGeminiClient(rootCtx, cfg.GeminiAPIKey); gErr != nil {
				logger.Warn("failed to initialize Gemini client", "error", gErr)
			} else {
				geminiGen = gc
			}
		}
		var geocoder providers.Geocoder
		if cfg.GeoapifyAPIKey != "" {
			geocoder = providers.NewGeoapifyGeocoder(cfg.GeoapifyAPIKey)
		}
		importer = agent.NewImporter(geminiGen, geocoder, agent.NewPGImportStore(pool), logger).WithModel(cfg.GeminiImportModel)

		weatherClient := providers.NewOpenMeteoClient(appCache)
		var geoClient *providers.GeoapifyClient
		if cfg.GeoapifyAPIKey != "" {
			geoClient = providers.NewGeoapifyClient(cfg.GeoapifyAPIKey, appCache)
		}
		rescueSelector := agent.NewGeminiRescueSelector(geminiGen).WithModel(cfg.GeminiRescueModel)
		bundleFetcher := rescue.NewLiveBundleFetcher(weatherClient, geoClient)
		rescueEngine := rescue.NewEngine(rescueSelector, bundleFetcher, sseHub, cfg.RescueFallbackPath, logger)
		rescueHandler = rescue.NewHandler(rescueEngine, tripStore, rescue.NewPGApplier(pool), tripStore, sseHub, logger)

		sentinelWatcher := sentinel.NewWatcher(
			weatherClient,
			rescueEngine,
			tripStore,
			sentinel.NewPGActiveTripLister(pool),
			appCache,
			sseHub,
			logger,
		)
		sentinelHandler = sentinel.NewHandler(sentinelWatcher, tripStore, tripStore, logger)
		go sentinelWatcher.Start(rootCtx, cfg.SentinelInterval)
	}

	var verifier auth.Verifier
	if cfg.JWKSURL != "" {
		lazyVerifier, err := auth.NewLazyJWKSVerifier(rootCtx, cfg.JWKSURL, cfg.JWTIssuer, cfg.JWTAudience)
		if err != nil {
			logger.Error("invalid JWKS configuration", "jwks_url", cfg.JWKSURL, "error", err)
			os.Exit(1)
		}
		verifier = lazyVerifier
		if lazyVerifier.Ready() {
			logger.Info("Better Auth EdDSA JWKS verifier configured", "jwks_url", cfg.JWKSURL)
		} else {
			logger.Warn("JWKS_URL not reachable at startup; verifier will initialize automatically once available", "jwks_url", cfg.JWKSURL)
		}
	}

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           newRouter(cfg, logger, verifier, tripHandler, importer, sseHandler, rescueHandler, sentinelHandler),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		logger.Info("TripMate backend listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server exited unexpectedly", "error", err)
			os.Exit(1)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop

	logger.Info("shutting down TripMate backend")
	rootCancel()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "error", err)
		os.Exit(1)
	}
	logger.Info("shutdown complete")
}

func newRouter(cfg config.Config, logger *slog.Logger, verifier auth.Verifier, tripHandler *trips.Handler, importer *agent.Importer, sseHandler *realtime.Handler, rescueHandler *rescue.Handler, sentinelHandler *sentinel.Handler) http.Handler {
	r := chi.NewRouter()

	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(middleware.Recoverer)
	r.Use(appmw.RequestLogger(logger))
	allowedOrigins := cfg.AllowedOrigins
	if len(allowedOrigins) == 0 && cfg.FrontendOrigin != "" {
		allowedOrigins = []string{cfg.FrontendOrigin}
	}
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   allowedOrigins,
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "Cache-Control", "Last-Event-ID"},
		ExposedHeaders:   []string{"X-Request-ID"},
		AllowCredentials: true,
		MaxAge:           300,
	}))

	// Strictly DB-free health check so Render stays warm without waking Neon Postgres.
	r.Get("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if err := json.NewEncoder(w).Encode(map[string]string{
			"status":  "ok",
			"service": "tripmate-backend",
		}); err != nil {
			logger.Error("failed to encode health response", "error", err)
		}
	})

	r.Route("/api", func(api chi.Router) {
		api.Use(auth.RequireAuth(verifier))

		api.Get("/me", func(w http.ResponseWriter, r *http.Request) {
			id, ok := auth.IdentityFromContext(r.Context())
			if !ok {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			if err := json.NewEncoder(w).Encode(id); err != nil {
				logger.Error("failed to encode /api/me response", "error", err)
			}
		})

		aiLimiter := appmw.NewRateLimiter(cfg.AIRateLimitPerMin)

		if importer != nil {
			api.Post("/trips/import", aiLimiter.Middleware(importer.HandleImport))
		} else {
			api.Post("/trips/import", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "trip importer unavailable"})
			})
		}

		if sseHandler != nil {
			api.Get("/trips/{tripId}/events", sseHandler.ServeHTTP)
		} else {
			api.Get("/trips/{tripId}/events", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "realtime sync unavailable"})
			})
		}

		if rescueHandler != nil {
			api.Post("/trips/{tripId}/rescue", aiLimiter.Middleware(rescueHandler.HandleRescue))
			api.Post("/trips/{tripId}/rescue/apply", rescueHandler.HandleApply)
		} else {
			rescueUnavailable := func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "rescue service unavailable"})
			}
			api.Post("/trips/{tripId}/rescue", rescueUnavailable)
			api.Post("/trips/{tripId}/rescue/apply", rescueUnavailable)
		}

		if sentinelHandler != nil {
			api.Post("/trips/{tripId}/sentinel/check", aiLimiter.Middleware(sentinelHandler.HandleCheck))
			api.Get("/trips/{tripId}/sentinel/rescue", sentinelHandler.HandleGetCachedRescue)
		} else {
			sentinelUnavailable := func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "sentinel service unavailable"})
			}
			api.Post("/trips/{tripId}/sentinel/check", sentinelUnavailable)
			api.Get("/trips/{tripId}/sentinel/rescue", sentinelUnavailable)
		}

		if tripHandler != nil {
			tripHandler.RegisterRoutes(api)
		} else {
			unavailable := func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "database unavailable"})
			}
			api.HandleFunc("/trips", unavailable)
			api.HandleFunc("/trips/*", unavailable)
		}
	})

	return r
}
