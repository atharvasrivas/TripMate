# TripMate — Architecture & Build Plan

This document outlines the system architecture, data boundaries, core invariants, and phased execution plan for TripMate based on [docs/blueprint.md](./docs/blueprint.md).

---

## 1. Core Design Philosophy (Deterministic Math + Grounded AI)

TripMate is an **advisory and one-tap rerouting co-pilot**—the traveler always approves itinerary changes. AI never invents venues and never performs financial or time arithmetic.

```mermaid
flowchart TD
    A["1. Disruption Trigger\n(Sentinel / 1-Tap Cancel + Refund / Demo Rain Trigger)"] --> B

    subgraph B["2. Concurrent Deterministic Data & Cache Layer (Go errgroup)"]
        direction LR
        B1["Open-Meteo API\nHourly rain & temp\n(forecast_days=7, timezone=auto)"]
        B2["Geoapify Places API\n10-15 enclosed venues"]
        B3["Geoapify Matrix + Routing\nScores candidates (x1.35 rain)\n+ GeoJSON polylines"]
        B4["OSM Opening Hours\nchneau/openhours/v2\nFlags closing-before-arrival"]
    end

    B --> C["3. Gemini Constraint Optimizer\n(gemini-3.8-flash + Strict ResponseSchema)\nSelects ONLY verified Candidate Place IDs\nor non-locked Stop IDs (Day-Swap)"]

    C --> D["4. Deterministic Validator & Math Engine (Go)\n• Verifies every Place ID & Stop ID\n• Rejects any plan touching isLocked == true\n• Exact budgetDeltaMinor (integer paise)\n• Exact transitDeltaMins & signed group splits"]

    D --> E["5. Persistence, Diff & Vector Map\nNeon Postgres Snapshot -> Direct Render SSE -> MapLibre GL + Diff UI"]
```

---

## 2. Non-Negotiable System Invariants

Every PR touching rescue planning, constraints, or expenses must preserve these rules:

1. **Locked Stops Are Untouchable:** Any stop with `isLocked == true` must never be moved, swapped, or cancelled by the rescue engine. Enforced programmatically in Go (`internal/rescue/`), not just via prompts.
2. **100% Grounded Venues:** Every replacement venue must match a verified Geoapify `place_id` from the candidate pool, and every Day-Swap must reference an existing non-locked `stop_id` in the trip.
3. **Exact Integer Money Math:** All budgets, expenses, refunds, cancellation fees, and split shares are stored and calculated in integer minor units (paise). `sum(shareMinor)` must always equal `amountMinor`.
4. **Resilient AI Fallback:** If Gemini returns HTTP 429 or times out during a demo, the rescue pipeline falls back cleanly to `backend/data/ubud_30.json` rather than crashing.
5. **Direct SSE & DB-Free Health:** Frontend connects directly to the Render Go backend for SSE (`@microsoft/fetch-event-source`, never proxied through Vercel). `GET /health` must never query Neon Postgres so Render stays warm without consuming Neon compute.

---

## 3. Database Ownership Boundary (Neon Postgres)

Both `frontend/` and `backend/` share one Neon Postgres database with strict table ownership:

| Owner | Tables | Notes |
| --- | --- | --- |
| **Better Auth (`frontend/`)** | `user`, `session`, `account`, `verification`, `jwks` | Managed by Better Auth; exposes `EdDSA` JWKS at `/api/auth/jwks`. |
| **Go Backend (`backend/db/migrations/`)** | `trips`, `trip_members`, `stops`, `expenses`, `expense_splits`, `settlement_transfers`, `trip_snapshots` | Managed via SQL migrations + `sqlc`. `trip_members.user_id` references Better Auth's `user(id)`. `trips.timezone` stores the trip's IANA timezone. |

---

## 4. Phased Build Roadmap

### Phase 0 — Repository & Governance Setup (Current)
- Public monorepo (`backend/`, `frontend/`, `docs/`) with foundational docs (`README.md`, `PLAN.md`, `CONTRIBUTING.md`).
- Strict `main` branch protection, `CODEOWNERS`, Issue/PR templates, CI workflow, and GitHub Project Board.
- **Exit gate:** `main` is protected, collaborators have Write access, and CI runs cleanly on PRs.

### Phase 1 — Auth Smoke Test, Neon DB, Invite Codes & Importer (Hours 0–6)
- Neon Postgres domain migrations + `sqlc` codegen.
- Better Auth (`EdDSA` JWT + Google OAuth + Email/Password) ↔ Go Chi JWKS middleware end-to-end smoke test.
- `POST /api/trips/import` using `gemini-3.5-flash-lite` + Geoapify geocoding.
- 6-character Trip Invite Code creation and join flow (`BALI-7X9Q`).
- Split-screen Next.js UI with MapLibre GL + OpenFreeMap and Timeline view.
- **Exit gate:** Two users on separate browsers can sign in, join the same trip via code, and see the imported itinerary on the map.

### Phase 2 — Grounded Rescue Engine, Live Splits & Multi-Phone SSE (Hours 6–14)
- Concurrent `errgroup` provider layer: Open-Meteo (`forecast_days=7`), Geoapify Places + Matrix (`1.35×` rain buffer) + Routing (GeoJSON polylines), and `openhours/v2`.
- `gemini-3.8-flash` structured rescue selector + Go deterministic validator & category-cost calculator returning Options A, B, C, and D.
- One-tap Cancel + Refund toggle (`refund` vs. `cancellation_fee` sunk cost).
- Live Expense Tracker (Equal / Exact / Percentage splits in paise), deterministic minimum-transfer settlement engine, and 3-state UPI QR (`qrcode.react`) flow.
- Direct Render SSE hub broadcasting itinerary, rescue, and expense updates to all joined phones.
- **Exit gate:** Triggering rain returns 4 verified rescue options with real route polylines, applying one updates all connected phones live, and splits balance to the exact paisa.

### Phase 3 — Proactive Sentinel, Undo & Invariant Tests (Hours 14–19)
- Proactive Sentinel loop (`time.Ticker` + manual trigger): `GO` / `CAUTION` / `NO_GO` weather scoring, closing-time watchdog, and background rescue pre-search with live SSE alerts.
- Versioned Postgres snapshots for instant 1-tap Undo + Before/After Diff UI.
- Automated Go unit tests verifying: 0 locked stops touched, 100% verified Place/Stop IDs, exact paisa split sums, and min-transfer accuracy.
- **Exit gate:** All Go invariant tests and frontend typecheck/build checks pass in CI.

### Phase 4 — Demo Polish & Gated Stretch (Hours 19–24)
- Pre-warm Render via `/health`, verify `ubud_30.json` fallback, and rehearse the Rahul/Tina/Anjali Ubud Day 2 live multi-phone walkthrough.
- **Strictly gated stretch goals** (only after core passes all tests): Offline PWA (`Dexie.js`), Browser Web Push / Inngest cron, Receipt Photo Scan, Flight-Delay stub, and Group Voting.
