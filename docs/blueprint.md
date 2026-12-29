# TripMate: Real-Time Travel Disruption Engine — Master Blueprint (v2.1 — Final Locked Spec)

> **Core Positioning:** *"TripMate is a proactive travel co-pilot that recalculates your day, map, and group budget around the bookings you can't move—the moment rain, closures, or cancellations break your plan."*
> **Core USP:** Don't just plan the perfect trip. Stay prepared when the plan changes. Built on a **100% free, zero-credit-card, ToS-compliant open-data stack** with a compiled Go backend engineered to not break under real-world chaos.

---

## 1. The Concept, Market Validation & Competitive Gap

### Why It Matters
Most travel tools focus on pre-trip inspiration and booking, then abandon travelers once the trip starts. Real trips break constantly: sudden monsoon rain, venue closures, transit slowdowns, or mid-trip budget shifts.

> [!NOTE]
> **Verified Market Validation (Expedia Group / YouGov — *"The AI Trust Gap"*, April 2026):** Across 5,700+ travelers surveyed (U.S., U.K., India), **53%** are comfortable letting AI suggest travel options and **40%** use AI to build itineraries, **66%** would not trust AI to buy/book on their behalf, and **only 8%** are comfortable letting AI directly book travel. Positioning TripMate as an **advisory & one-tap rerouting co-pilot**—where the traveler approves every change—aligns with real user trust.

### Honest Competitive Landscape

| Category | What They Already Do Well | Where TripMate Fills the Gap |
| :--- | :--- | :--- |
| **TripIt Pro** | Organizes bookings, real-time flight/gate alerts, alternate flight search. | Stops at transit/flights; does not reroute local day-by-day activities or daily group budget. |
| **Wanderlog / Mindtrip** | Strong pre-trip split-screen maps, route optimization, collaboration, POI discovery. | Built for pre-trip planning rather than proactive weather-triggered disruption recovery with refund/split ledgers. |
| **Generic AI Chatbots** | Fast text brainstorming and static itinerary drafts. | No live weather monitoring, no persistent locked-booking constraints, no verified routing matrix, prone to inventing closed/non-existent venues. |

---

## 2. Complete Feature Architecture (24-Hour Hackathon Scope Aligned)

### Must-Build Core (Hours 0–16)
1. **Dual-Mode Smart Trip Importer:** One unified input box handles both:
   - *Messy WhatsApp chats / notes* → extracts stops, auto-locks pre-paid bookings, geocodes places via Geoapify (`gemini-3.5-flash-lite`).
   - *Parameters-only prompts* (city, dates, budget, vibe) → fetches verified POIs and assembles a grounded starting plan.
2. **Hard vs. Soft Constraint Locking:**
   - **Locked (Hard Constraint):** Pre-paid tickets, flights, confirmed dinner reservations. Go code programmatically rejects any plan that moves or cancels these.
   - **Flexible (Soft Constraint):** Sightseeing, cafes, open activities that can be swapped, shifted, or skipped.
3. **Proactive Automatic Sentinel & Background Rescue Search (Core USP):**
   - Evaluates upcoming stops against **Open-Meteo** hourly forecasts (`timezone=auto`, `forecast_days=7`) and **OSM `opening_hours`** (`github.com/chneau/openhours/v2`):
     - **Automatic Weather Go / No-Go Evaluator:** Scores upcoming stops (`GO` / `CAUTION` / `NO_GO`) based on rain probability (`> 60%`), precipitation intensity, or heat (`> 38°C`) vs `outdoor`/`category_inferred_indoor`.
     - **Automatic Venue Closing Watchdog:** Checks stored `opening_hours_raw` against scheduled arrival (including `1.35×` rain-buffer spillover) to flag venues that are closed or closing before arrival. *(Sudden unannounced local closures are handled via 1-tap "Cancelled / Closed" + instant group sync).*
     - **Automatic Pre-Search & Alerting:** On any `NO_GO` weather or closing conflict, Sentinel automatically runs Geoapify + Gemini in the background, pre-computes the Rescue Plans, and pushes a live SSE alert so recovery is ready in 1 tap.
   - Triggered automatically via Go `time.Ticker` (or optional Inngest webhook) + a manual *"Run Sentinel Check / Demo Rain Trigger"* button.
4. **One-Tap Cancellation & Refund Flow:** Every stop card includes a 1-tap *"Cancelled / Closed"* button with a **Refund Toggle**—either crediting refunded cash back into Remaining Budget & Group Split, or marking non-refundable spend as sunk cost.
5. **Grounded Multi-Option Rescue Engine:** Queries verified nearby enclosed-category venues + rain-buffered route times + real MapLibre route polylines, then returns **4 one-tap choices**:
   - **Option A (Budget Guardian):** Keeps total spend under remaining budget (using Go's deterministic category-cost table + `no_fee = ₹0`).
   - **Option B (Minimum Friction):** Closest `category_inferred_indoor` alternative (museums, malls, indoor spas, craft studios, specialty cafes).
   - **Option C (Smart Day-Swap):** Moves today's disrupted outdoor stop to a verified sunny slot later in the trip (`forecast_days=7`) and pulls an existing indoor activity forward.
   - **Option D (Just Skip & Keep Slot Free):** Removes the cancelled stop, updates the budget ledger, and leaves the slot free to rest.
6. **Live Expense Tracker & Group Split (Splitwise-Style):**
   - Tracks **Total Budget**, **Actual Spent**, and **Projected Remaining** in integer minor units (paise) so splits like `₹650 ÷ 3 = ₹216.67 + ₹216.67 + ₹216.66` balance to the exact paisa.
   - **Split Modes:** **Equal**, **Exact**, and **Percentage** splits across trip members.
   - **Minimum-Transfer Settlement Engine:** Deterministic greedy algorithm computes the fewest transfers needed, with explicit signed math for `spend`, `cancellation_fee`, and `refund`.
   - **Hackathon-Safe Settlement Flow (No Razorpay Needed):** 3-state tracker (`unpaid` → `pending_confirmation` → `paid`) + **scannable UPI QR code (`qrcode.react`) & Copy UPI ID/Amount** (avoids GPay/PhonePe personal-VPA web-intent blocks). *(Razorpay / in-app checkout is post-hackathon).*
7. **Full Sign-In, Trip Invite Code & Real-Time Multi-Phone Sync:**
   - Authenticated via **Better Auth** (Email/Password + Google OAuth). Every trip generates a **6-character Invite Code** (e.g., `BALI-7X9Q`) + QR/link.
   - Any disruption rescue, lock/cancel, expense log, or settlement update **syncs live across all joined phones** via **Native Go SSE**.
8. **Visual Before/After Diff, Live Pipeline Trace & Undo Snapshots:** Shows removed stops (red), added stops (green), real Geoapify Routing polylines on MapLibre GL, live SSE execution trace, and saves a versioned Postgres snapshot for instant undo.

### Phase 4 — If Time Permits (Strictly Gated After Core Passes Tests)
- **Offline-First PWA (`Dexie.js` / IndexedDB)** for zero-signal travel.
- **Browser Web Push / Scheduled Inngest Cron** (beyond Go ticker).
- **Receipt Photo Scanning** (`gemini-3.5-flash-lite` multimodal).
- **Flight-Delay Webhook Simulator** (pluggable `FlightProvider` stub).
- **Collaborative Group Voting** on rescue options.

---

## 3. Unified Walkthrough Example (Rahul, Tina & Anjali in Ubud, Bali)

- **Scenario:** **Rahul, Tina, and Anjali** (3 friends) are on a **5-day Bali trip** with a budget of **₹40,000 each** (₹1,20,000 group; ₹14,200/person = ₹42,600 remaining). On **Day 2 in Ubud**, they have a **non-refundable sunset dinner locked at 19:00**.
- **The Disruption:** At **09:00**, heavy rain cancels their Tegalalang Rice Terrace tour and threatens their 14:00 Campuhan Ridge Walk.

| Time Slot | Original Day 2 Plan | Status | Rescued Plan (Option A: Budget Guardian) |
| :--- | :--- | :--- | :--- |
| **09:00 – 12:30** | Tegalalang Rice Terrace *(Outdoor)* | Cancelled (Rain) | Local Art Museum & Indoor Craft Studio *(Nearby in Ubud)* |
| **14:00 – 16:30** | Campuhan Ridge Walk *(Outdoor)* | Disrupted (Rain) | Indoor Specialty Coffee Roastery *(`category_inferred_indoor`)* |
| **19:00 – 21:00** | Pre-booked Sunset Dinner | **Locked** | Preserved unchanged; departure adjusted with **1.35× rain buffer** |

- **Result:** With one tap, the group avoids getting stranded, keeps their locked 7 PM dinner, saves an illustrative **₹650 total** (`₹216.67 + ₹216.67 + ₹216.66` per person), and gets their outdoor rice terrace offered as a **Day 4 sunny-slot swap**.

---

## 4. Anti-Wrapper System Architecture (Deterministic Math + Grounded AI)

```mermaid
flowchart TD
    A["1. Disruption Trigger\n(Proactive Sentinel / 1-Tap Cancel + Refund / Demo Rain Trigger)"] --> B

    subgraph B["2. Concurrent Deterministic Data & Cache Layer (Go errgroup)"]
        direction LR
        B1["Open-Meteo API\nHourly rain & temp\n(forecast_days=7, timezone=auto)\nCache: 30m"]
        B2["Geoapify Places API\n10-15 enclosed venues\nCache: 6h"]
        B3["Geoapify Route Matrix + Routing\nMatrix scores candidates (x1.35 rain)\nRouting API returns GeoJSON polylines"]
        B4["OSM Opening Hours\nchneau/openhours/v2\nFlags closing-before-arrival"]
    end

    B --> C["3. Gemini Constraint Optimizer\n(gemini-3.8-flash + Strict ResponseSchema)\nRULE: Select ONLY from verified Candidate Place IDs\nor non-locked existing Stop IDs (for Day-Swap).\nNEVER invent places. NEVER do money/time math."]

    C --> D["4. Deterministic Validator & Math Engine (Go)\n• Verifies every Candidate Place ID & Day-Swap Stop ID\n• Rejects any plan touching isLocked == true\n• Computes exact budgetDeltaMinor (category-cost table + ledger)\n• Computes exact transitDeltaMins & signed group splits"]

    D --> E["5. Persistence, Diff & Vector Map\nNeon Postgres Snapshot -> Direct Render SSE -> MapLibre GL + Diff UI + 1-Tap Apply"]
```

---

## 5. Final Locked Tech Stack (Verified Dec 2026 — Zero Changes Needed Later)

| Layer | Final Locked Stack | Why It's Fast & Won't Break | Verified Free Tier & Operational Rules |
| :--- | :--- | :--- | :--- |
| **Backend Engine** | **Go 1.24+** + **Chi** + **`sqlc` + `pgx`** + **`google.golang.org/genai`** + **`openhours/v2`** + **Native SSE** | Compiled, statically typed, zero runtime type crashes. `errgroup` fans out APIs in parallel (<25 MB RAM). `sqlc` catches SQL bugs at compile time. Native SSE (`http.Flusher`) avoids WebSocket bloat. | **Render Free Tier** (no card, 750 hrs/mo, 5 GB egress/mo, 100-min SSE timeout). *Rule:* Add a **DB-free `/health`** endpoint pinged every 10m during demos to prevent ~50s cold starts without waking Neon. |
| **Frontend Web App** | **Next.js (App Router) + React 19 + TypeScript (Strict)** + **Tailwind CSS + shadcn/ui** + **`qrcode.react`** | Type-safe UI, fast build, scannable UPI QR codes, direct SSE to Render via `@microsoft/fetch-event-source` (never proxied through Vercel). | **Vercel Hobby Tier** (free, no card, non-commercial). *(`Dexie.js` PWA strictly gated to Phase 4).* |
| **Database** | **Neon Postgres** (`sqlc` in Go) | Serverless Postgres with **Scale-to-Zero** (auto-wakes in ~300ms, never permanently pauses after 7 days) + 10 instant branches. | **Neon Free Tier** (no card, **1 GB storage**, 100 CU-hrs/mo, 5 GB egress/mo). *Rule:* Align with Better Auth `user` table + include `trips.timezone`. |
| **Authentication** | **Better Auth** (Email/Password + Google OAuth + **`jwt()` plugin**) | Open-source, self-hosted in Neon Postgres, zero vendor lock-in. Issues `EdDSA` (Ed25519) JWTs at `/api/auth/jwks`, verified statelessly in Go via `golang-jwt/jwt/v5` + `MicahParks/keyfunc/v3`. | **100% Free** (no card, no MAU cap). Full sign-in required for real trips; landing-page Demo Mode uses isolated mock data. |
| **Interactive Map** | **MapLibre GL JS** + **OpenFreeMap** vector tiles | 60 FPS WebGL vector maps, smooth camera transitions, renders Geoapify GeoJSON route polylines cleanly. | **100% Free, NO API key, NO card, commercial use allowed.** Display attribution: *© OpenStreetMap contributors, OpenFreeMap, OpenMapTiles*. |
| **AI Engine** | **Google GenAI Go SDK** (`google.golang.org/genai`) | Native Structured Outputs (`ResponseSchema`) guarantee valid JSON. | **Google AI Studio Free Tier** (no card). **`gemini-3.5-flash-lite`** (importer) + **`gemini-3.8-flash`** (rescue selector). *Rule:* Fallback to `ubud_30.json` on HTTP 429. |
| **Places & Routing** | **Geoapify Places + Route Matrix + Routing API** | Clean REST JSON, OSM-backed, caching allowed with attribution (`Powered by Geoapify \| © OpenStreetMap contributors`). | **3,000 credits/day free**, no card, commercial use allowed. Matrix = `max(S,T)*min(S,T,10)`. **Routing API (`/v1/routing`)** supplies MapLibre GeoJSON polylines; **Go category-cost table** supplies INR estimates (`no_fee = ₹0`). |
| **Weather** | **Open-Meteo API** | Keyless GET endpoint returning hourly rain & temp (`timezone=auto`, `forecast_days=7`). | **<10,000 calls/day** (5k/hr, 600/min), no API key. *Caveat:* Free tier is non-commercial only; upgrade to paid commercial key before monetizing. |
| **Cache, Sync & Alerts** | **Native Go SSE** + **Go In-Memory TTL / Optional Upstash Redis** + **Go Ticker / Optional Inngest** | Live multi-phone sync via Go SSE rooms (`tripId`). In-memory TTL cache (or Upstash Redis: 500k cmds/mo, 250 MB) cuts duplicate API calls. | **No Resend needed** (free tier requires custom domain; use SSE in-app alerts + optional Browser Web Push). |
| **Flight Data** | **Pluggable `FlightProvider` Interface** *(Phase 4 Stub)* | Decoupled from dead Amadeus Self-Service (shut down July 17, 2026). | Phase 4 mock delay trigger only; evaluate AeroDataBox / Duffel post-hackathon. |

---

## 6. Production-Ready Data Schema (Fixed & Complete)

```typescript
// Persisted Stop entity (mirrors Neon Postgres `stops` table)
export interface Stop {
  id: string;                      // UUID
  tripId: string;                  // FK -> trips.id
  dayNumber: number;               // 1-indexed day of trip
  date: string;                    // ISO date "2027-01-16"
  orderIndex: number;              // Deterministic ordering within day
  externalPlaceId?: string;        // Verified Geoapify place_id
  name: string;
  lat: number;
  lng: number;
  startTime: string;               // "09:00" (24h in trips.timezone)
  durationMins: number;
  category: "sightseeing" | "food" | "hotel" | "activity" | "transit";
  environment: "outdoor" | "category_inferred_indoor";
  openingHoursRaw?: string;        // OSM opening_hours string (parsed via openhours/v2)
  isLocked: boolean;               // Hard constraint (Go rejects any plan moving this)
  currency: string;                // e.g., "INR"
  costSource: "user" | "estimated_category_cost" | "free_osm";
  estimatedCostMinor: number;      // Integer minor units (paise)
  actualCostMinor?: number;        // Filled when spent
  refundedAmountMinor?: number;    // Credited back on refund
  status: "ok" | "disrupted" | "cancelled" | "swapped";
  disruptionReason?: string;
}

// Strict JSON schema returned by Gemini (NO arithmetic fields; supports Day-Swap!)
export interface LlmRescuePlanSelection {
  strategy: "budget" | "proximity" | "dayswap";
  title: string;                   // e.g., "Budget Guardian"
  rationale: string;               // 1-line human-readable trade-off
  replacedStopIds: string[];       // Must ONLY reference non-locked disrupted stop IDs
  selectedCandidatePlaceIds: {
    candidatePlaceId: string;      // MUST exist in verified Geoapify Candidate Pool
    targetStartTime: string;
    targetDurationMins: number;
    targetDayNumber: number;
  }[];
  rescheduledExistingStops: {      // Required for Option C (Smart Day-Swap)
    stopId: string;                // MUST exist in current trip & isLocked === false
    targetDayNumber: number;
    targetStartTime: string;
  }[];
}

// Final hydrated RescueOption computed deterministically by Go Backend
export interface RescueOption {
  id: "budget" | "proximity" | "dayswap" | "skip";
  title: string;
  summary: string;
  budgetDeltaMinor: number;        // Go-calculated exact integer delta (paise)
  perPersonDeltaMinor: number[];   // Exact paisa shares summing to budgetDeltaMinor
  transitDeltaMins: number;        // Go-calculated from Geoapify Matrix × 1.35 rain buffer
  routeGeoJson?: object;           // GeoJSON LineString from Geoapify Routing API
  replacedStopIds: string[];
  newStops: Stop[];                // Hydrated from verified Geoapify or rescheduled stops
  verifiedAt: string;              // ISO timestamp
}

// Authenticated Group Access (Invite Code) & Splitwise-Style Ledger
export interface TripMember {
  id: string;
  tripId: string;
  userId: string;                  // NOT NULL FK -> Better Auth `user.id`
  displayName: string;
  upiId?: string;                  // Optional (renders scannable UPI QR + Copy button)
  role: "owner" | "editor" | "viewer";
  joinedViaCode: string;           // e.g., "BALI-7X9Q"
}

export interface Expense {
  id: string;
  tripId: string;
  stopId?: string;                 // Links cancellation fees & refunds to stops
  paidByMemberId: string;          // Payer (spend/fee) OR Refund Recipient (refund)
  title: string;
  type: "spend" | "refund" | "cancellation_fee";
  amountMinor: number;             // Integer paise
  currency: string;
  splitType: "equal" | "exact" | "percentage";
  splits: {
    memberId: string;
    shareMinor: number;            // Backend-verified: sum(shareMinor) === amountMinor
    percentage?: number;
  }[];
  createdAt: string;
}

export interface SettlementTransfer {
  id: string;
  tripId: string;
  fromMemberId: string;            // Debtor
  toMemberId: string;              // Creditor
  amountMinor: number;             // Minimum-transfer simplified amount (paise)
  status: "unpaid" | "pending_confirmation" | "paid";
  updatedAt: string;
}
```

---

## 7. Team CodeBlooded 24-Hour Build Roadmap (3-Person Ownership)

- **Atharva Srivastava (Tech Lead — Backend Architecture, AI/Automation & Integration):** Go project skeleton (`cmd/server`, Chi router, middleware, config), `db/migrations/` + `sqlc` setup, Better Auth EdDSA JWKS ↔ Go auth middleware (`internal/auth/`), `internal/agent/`, `internal/providers/`, `internal/rescue/`, `internal/sentinel/`, `internal/realtime/` (SSE hub), `ubud_30.json`, constraint tests, code reviews & final QA.
- **Arya Verma (Backend Features, DevOps & Pitch):** `sqlc` queries for trips/members/expenses, Invite Code join flow, `internal/splits/` (signed split + min-transfer engine + tests), Undo snapshots, `.env` setup, Vercel & Render deployment, Pitch.
- **Tarushi Malhotra (Frontend & UI/UX):** Next.js App Router, MapLibre GL + OpenFreeMap + Geoapify polylines, Timeline + Lock/Cancel modals, Before/After Diff UI + Live SSE trace, Budget/Split UI + UPI QR (`qrcode.react`), Chaos Simulator.

1. **Phase 1 (Hours 0–6) — Auth Smoke Test, Neon DB, Invite Codes & Importer:** Neon Postgres tables + Better Auth `EdDSA` JWKS ↔ Go Chi middleware smoke test; `POST /api/trips/import` (`gemini-3.5-flash-lite`); 6-char Invite Code join; split-screen MapLibre + Timeline.
2. **Phase 2 (Hours 6–14) — Grounded Rescue Engine, Live Split & Multi-Phone SSE:** Concurrent `errgroup` fetcher (Open-Meteo `forecast_days=7` + Geoapify Places + Matrix × 1.35 + Routing GeoJSON + `openhours/v2`); `gemini-3.8-flash` + Go Lock/ID/Day-Swap validator + category-cost math; Live Expense Tracker + signed Min-Transfer Splits + UPI QR; Direct Render SSE sync.
3. **Phase 3 (Hours 14–19) — Proactive Sentinel, Undo & End-to-End Tests:** Automatic Sentinel (`GO`/`CAUTION`/`NO_GO` weather + closing-time watchdog + background pre-search); versioned Undo snapshots; automated unit tests (0 locked stops changed, 100% verified IDs, exact paisa split sums).
4. **Phase 4 (Hours 19–24) — Demo Polish & Optional Stretch:** Pre-warm Render (`/health`), verify `ubud_30.json` fallback, rehearse Rahul/Tina/Anjali Day 2 live multi-phone demo; add Dexie PWA / Web Push / Flight Simulator only if time permits.
