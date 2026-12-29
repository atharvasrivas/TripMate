# TripMate

Waze for your travel itinerary.

TripMate is a proactive AI co-pilot that detects mid-trip disruptions like rain, closures, or delays and generates verified, one-tap rescue plans while protecting your locked bookings. Built for real-world group travel, friends join via a single trip code to get live synced schedules, automated refund tracking, and Splitwise-style expense splits on every phone.

Built by Team CodeBlooded.

## What TripMate Does

- **Dual-Mode Smart Trip Importer:** Paste messy WhatsApp chats/notes or enter basic trip parameters (city, dates, budget, vibe) to generate a geocoded, constraint-aware itinerary.
- **Hard vs. Soft Constraint Locking:** Mark pre-paid tickets, flights, or confirmed reservations as **Locked**. The Go backend programmatically rejects any rescue plan that moves or cancels a locked stop.
- **Proactive Sentinel & Background Rescue Search:** Monitors upcoming stops against Open-Meteo hourly forecasts (`GO` / `CAUTION` / `NO_GO`) and OSM `opening_hours` (with a `1.35×` rain travel buffer), pre-computing rescue options and pushing live SSE alerts.
- **One-Tap Rescue Plans (4 Verified Options):**
  - **Option A — Budget Guardian:** Stays under remaining budget using deterministic category-cost math.
  - **Option B — Minimum Friction:** Closest verified enclosed/indoor alternative (`category_inferred_indoor`).
  - **Option C — Smart Day-Swap:** Moves today's outdoor stop to a verified sunny slot later in the trip and pulls an indoor activity forward.
  - **Option D — Skip & Keep Slot Free:** Removes the disrupted stop, updates the budget ledger, and leaves the slot open.
- **One-Tap Cancellation & Refund Tracking:** Toggle whether a cancelled stop was refunded (credited back to Remaining Budget & Group Split) or sunk cost.
- **Live Group Sync & Splitwise-Style Expenses:** Join a trip with a 6-character invite code (e.g., `BALI-7X9Q`) for real-time multi-phone sync over SSE, integer-paise Equal/Exact/Percentage splits, minimum-transfer settlements, and scannable UPI QR codes.
- **Before/After Diff & Undo Snapshots:** Visual diff (removed vs. added stops), real Geoapify route polylines on MapLibre GL, and versioned Postgres snapshots for instant undo.

## Repository Layout

```text
TripMate/
├── backend/              # Go 1.24+ API, Chi, sqlc/pgx, Gemini SDK, Sentinel, Splits, Native SSE
│   ├── cmd/server/       # Server entrypoint & DB-free /health
│   ├── internal/         # auth, config, trips, splits, providers, agent, rescue, sentinel, realtime
│   ├── db/               # SQL migrations, sqlc queries, generated DB code
│   └── data/             # Static fallback fixtures (e.g., ubud_30.json)
├── frontend/             # Next.js (App Router), React 19, TypeScript, Tailwind, shadcn/ui, MapLibre GL
│   ├── app/              # Pages & Better Auth route handlers (/api/auth/[...all])
│   ├── components/       # Map, Timeline, Diff UI, Splits, UPI QR, Chaos Simulator
│   └── lib/              # Auth client, API client, direct Render SSE client, shared types
├── docs/                 # Master specification (blueprint.md)
├── PLAN.md               # Architecture, invariants, and phased build roadmap
└── CONTRIBUTING.md       # Team roles, branch/PR workflow, and ground rules
```

## Tech Stack

| Layer | Technology |
| --- | --- |
| **Backend** | Go 1.24+, Chi, `sqlc`, `pgx`, `google.golang.org/genai`, `openhours/v2`, Native SSE |
| **Frontend** | Next.js (App Router), React 19, TypeScript (Strict), Tailwind CSS, shadcn/ui, `qrcode.react` |
| **Database** | Neon Postgres (Serverless, Scale-to-Zero) |
| **Auth** | Better Auth (Email/Password + Google OAuth + `jwt()` EdDSA JWKS verified in Go) |
| **Maps & Routing** | MapLibre GL JS + OpenFreeMap vector tiles + Geoapify Places, Matrix & Routing APIs |
| **Weather** | Open-Meteo API (`forecast_days=7`, `timezone=auto`) |
| **AI Models** | `gemini-3.5-flash-lite` (importer) & `gemini-3.8-flash` (rescue selector, strict `ResponseSchema`) |
| **Hosting** | Vercel (Frontend) + Render (Go Backend) |

## Local Setup

### Prerequisites
- [Go 1.24+](https://go.dev/dl/)
- [Node.js 20+](https://nodejs.org/)
- [sqlc](https://docs.sqlc.dev/en/latest/overview/install.html) (for regenerating DB code after SQL changes)
- Free API keys for Neon Postgres, Google AI Studio (Gemini), Geoapify, and Google OAuth (for Better Auth)

### 1. Clone the repository
```bash
git clone https://github.com/atharvasrivas/TripMate.git
cd TripMate
```

### 2. Configure environment variables
```bash
cp backend/.env.example backend/.env
cp frontend/.env.example frontend/.env.local
```
Fill in your local keys in both files. Never commit `.env` or `.env.local`.

### 3. Run the backend (once scaffolded in Phase 1)
```bash
cd backend
go run ./cmd/server
```

### 4. Run the frontend (once scaffolded in Phase 1)
```bash
cd frontend
npm install
npm run dev
```

## Roadmap & Contributing

- See [PLAN.md](./PLAN.md) for the system architecture, non-negotiable invariants, and phased roadmap.
- See [CONTRIBUTING.md](./CONTRIBUTING.md) for team roles, branching rules, and PR review guidelines.
- See [docs/blueprint.md](./docs/blueprint.md) for the full locked specification.

## Attribution

- Map data & tiles: © OpenStreetMap contributors, OpenFreeMap, OpenMapTiles
- Places & routing: Powered by Geoapify | © OpenStreetMap contributors
- Weather forecasts: Open-Meteo
