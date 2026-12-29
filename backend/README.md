# TripMate Backend (Go)

Compiled Go 1.24+ API server powering deterministic itinerary validation, grounded AI rescue planning, proactive weather/venue monitoring, group expense splitting, and live multi-phone SSE sync.

## Planned Layout

```text
backend/
├── cmd/server/           # Entrypoint, Chi router, DB-free /health
├── internal/
│   ├── auth/             # Better Auth EdDSA JWKS verification (golang-jwt + keyfunc)
│   ├── config/           # Environment configuration
│   ├── trips/            # Trips, stops, invite codes, undo snapshots
│   ├── splits/           # Signed expense ledger & minimum-transfer settlement engine
│   ├── providers/        # Open-Meteo, Geoapify (Places/Matrix/Routing), openhours/v2
│   ├── agent/            # Google GenAI Go SDK client & strict ResponseSchema prompts
│   ├── rescue/           # Deterministic lock/ID validator, category-cost math, 4-option builder
│   ├── sentinel/         # Weather Go/No-Go, closing watchdog & background pre-search
│   └── realtime/         # Native Go SSE hub (tripId rooms)
├── db/
│   ├── migrations/       # SQL migrations for TripMate domain tables
│   ├── queries/          # sqlc SQL queries
│   └── sqlc/             # Generated type-safe Go queries
└── data/                 # Static fallback fixtures (ubud_30.json)
```

## Local Checks (Once Scaffolded in Phase 1)

```bash
go fmt ./...
go vet ./...
go test ./...
```
