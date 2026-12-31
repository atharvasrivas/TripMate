# TripMate Backend API & SSE Contract

This document is the authoritative, code-verified API reference between the Next.js frontend (`frontend/`) and the Go backend (`backend/`). Every endpoint, JSON field, enum, and SSE event below matches the Go structs and Chi router merged on `main`.

---

## 1. Base URLs & Authentication

- **Local Go Backend:** `http://localhost:8080` (`NEXT_PUBLIC_API_URL`)
- **Production Go Backend:** Render web service URL (`NEXT_PUBLIC_API_URL`)
- **Health Check (Unauthenticated, DB-free):**
  - `GET /health` → `200 OK` `{ "status": "ok", "service": "tripmate-backend" }`
- **All `/api/*` endpoints require a Better Auth EdDSA (Ed25519) Bearer JWT:**
  - Call `getAuthToken()` from `frontend/lib/auth-client.ts` (uses Better Auth `jwtClient()`).
  - Send header: `Authorization: Bearer <jwt>`
  - **Auth errors:** `401 Unauthorized` `{ "error": "..." }` if missing/expired/invalid; `403 Forbidden` if not a trip member or insufficient role (`viewer < editor < owner`).
- **Money Convention (Non-Negotiable):**
  - Every monetary field ending in `Minor` is an **integer in minor units (paise for INR)** — e.g., `₹650.00` = `65000`.
  - Never use floating-point numbers for money calculations. Format for display as `(amountMinor / 100).toFixed(2)`.

---

## 2. Live Endpoints on `main`

### 2.1 Auth Identity

| Method | Path | Min Role | Response (`200 OK`) |
|---|---|---|---|
| `GET` | `/api/me` | Authenticated | `{ "userId": string, "email": string, "name": string }` |

---

### 2.2 Trips, Stops & Lock Toggle (`internal/trips`)

| Method | Path | Min Role | Description |
|---|---|---|---|
| `GET` | `/api/trips` | Authenticated | List all trips the current user belongs to (`TripDTO[]`). |
| `POST` | `/api/trips` | Authenticated | Create a new trip (`201 Created` → `TripDTO`). Creator becomes `owner`. |
| `POST` | `/api/trips/join` | Authenticated | Join a trip via 6-char invite code (`200 OK` → `JoinTripResponse`). Idempotent. |
| `GET` | `/api/trips/{tripId}` | `viewer` | Get trip + ordered stops (`TripDetailDTO`). |
| `PATCH` | `/api/trips/{tripId}` | `owner` | Partial update trip fields (`200 OK` → `TripDTO`). |
| `DELETE` | `/api/trips/{tripId}` | `owner` | Delete trip (`204 No Content`). |
| `GET` | `/api/trips/{tripId}/invite` | `owner` | Get trip's 6-char invite code (`{ tripId, inviteCode }`). |
| `POST` | `/api/trips/{tripId}/invite/regenerate` | `owner` | Regenerate 6-char invite code (`{ tripId, inviteCode }`). |
| `GET` | `/api/trips/{tripId}/members` | `viewer` | List trip members (`TripMemberDTO[]`). |
| `PATCH` | `/api/trips/{tripId}/members/me` | `viewer` | Update own `displayName` and/or `upiId` (validated `name@bank` regex). |
| `PATCH` | `/api/trips/{tripId}/members/{memberId}/role` | `owner` | Update member role (`owner` \| `editor` \| `viewer`). Sole owner cannot be demoted. |
| `GET` | `/api/trips/{tripId}/stops` | `viewer` | List deterministically ordered stops (`StopDTO[]`). Read-only (no SSE emitted). |
| `POST` | `/api/trips/{tripId}/stops` | `editor` | Add stop (`201 Created` → `StopDTO`). Broadcasts `itinerary_updated`. |
| `PATCH` | `/api/trips/{tripId}/stops/reorder` | `editor` | Reorder stops (`{ stops: [{ stopId, dayNumber, orderIndex }] }` → `StopDTO[]`). Broadcasts `itinerary_updated`. |
| `GET` | `/api/trips/{tripId}/stops/{stopId}` | `viewer` | Get single stop (`StopDTO`). |
| `PATCH` | `/api/trips/{tripId}/stops/{stopId}` | `editor` | Partial update stop (`200 OK` → `StopDTO`). Broadcasts `itinerary_updated`. |
| `DELETE` | `/api/trips/{tripId}/stops/{stopId}` | `editor` | Delete stop (`204 No Content`). **Returns `409 Conflict` if `isLocked == true` (must unlock first).** |
| `PATCH` | `/api/trips/{tripId}/stops/{stopId}/lock` | `editor` | Toggle lock (`{ "isLocked": boolean }` → `StopDTO`). Broadcasts `itinerary_updated`. |

**Enums (enforced by Go + Postgres CHECK constraints):**
- `category`: `"sightseeing" | "food" | "hotel" | "activity" | "transit"`
- `environment`: `"outdoor" | "category_inferred_indoor"`
- `costSource`: `"user" | "estimated_category_cost" | "free_osm"`
- `status`: `"ok" | "disrupted" | "cancelled" | "swapped"`
- `role`: `"owner" | "editor" | "viewer"`

---

### 2.3 Dual-Mode Smart Trip Importer (`internal/agent`)

- **`POST /api/trips/import`** (Authenticated, `201 Created` → `TripDetailDTO`)
- **Mode 1 (Messy WhatsApp / Notes Text):**
  ```json
  {
    "rawText": "Bali 5 days Jan 15-19, Rahul/Tina/Anjali, ₹1,20,000 budget. Day 2: Tegalalang Rice Terrace 9am, Pre-booked Sunset Dinner 7pm (paid ₹3000)...",
    "currency": "INR"
  }
  ```
- **Mode 2 (Parameters-Only Grounded Generator):**
  ```json
  {
    "title": "Bali 5-Day Trip",
    "destination": "Ubud, Bali",
    "timezone": "Asia/Makassar",
    "startDate": "2027-01-15",
    "endDate": "2027-01-19",
    "currency": "INR",
    "totalBudgetMinor": 12000000,
    "vibe": "nature, cafes, and local art"
  }
  ```
- **Errors:** `400` invalid input, `429` Gemini rate-limited, `503` API keys unconfigured.

---

### 2.4 AI Rescue Engine (`internal/rescue`)

- **`POST /api/trips/{tripId}/rescue`** (Min role: `editor`, `200 OK` → `RescueResponse`)
  - Request body (all fields optional):
    ```json
    {
      "dayNumber": 2,
      "disruptedStopIds": ["<stop-uuid>"],
      "reason": "Heavy monsoon rain",
      "isRaining": true,
      "memberCount": 3
    }
    ```
  - Returns **4 verified options** (`options` array in order: `budget`, `proximity`, `dayswap`, `skip`), each with exact integer-paise `budgetDeltaMinor`, `perPersonDeltaMinor` (sums to `budgetDeltaMinor`), `transitDeltaMins` (1.35× rain-buffered), `routeGeoJson` (MapLibre GeoJSON), `replacedStopIds`, and `newStops`.
  - Streams live `rescue_trace` SSE events while running.
- **`POST /api/trips/{tripId}/rescue/apply`** (Min role: `editor`, `200 OK` → `ApplyRescueResponse`)
  - Request body: `{ "option": <RescueOption> }`
  - Atomically deletes `replacedStopIds` and inserts `newStops` inside a single Postgres transaction.
  - **Returns `422 Unprocessable Entity`** if the option attempts to touch any stop with `isLocked == true`.
  - Broadcasts `itinerary_updated` (`{ action: "rescue_applied", optionId }`) on success.

---

### 2.5 Proactive Sentinel (`internal/sentinel`)

- **`POST /api/trips/{tripId}/sentinel/check`** (Min role: `editor`, `200 OK` → `CheckResult`)
  - Request body (all fields optional; empty `{}` works):
    ```json
    {
      "dayNumber": 2,
      "simulateRain": true,
      "reason": "Demo monsoon trigger",
      "rainProbThreshold": 60,
      "heatThresholdC": 38,
      "baseTransitMins": 20
    }
    ```
  - Evaluates weather Go/No-Go (`GO` | `CAUTION` | `NO_GO`) and `openhours/v2` closing watchdog (`1.35×` rain spillover).
  - On any `NO_GO`, automatically pre-computes 4 rescue options for unlocked stops, caches them (30m TTL), and broadcasts a live `sentinel_alert` over SSE.
- **`GET /api/trips/{tripId}/sentinel/rescue`** (Min role: `viewer`, `200 OK` → `RescueResponse` or `404 Not Found`)
  - Instant 1-tap retrieval of the cached pre-computed 4-option rescue plan for this trip.

---

### 2.6 Real-Time Sync SSE (`internal/realtime`)

- **`GET /api/trips/{tripId}/events`** (Min role: `viewer`, `Content-Type: text/event-stream`)
- **Important:** Connect directly to the Go backend (`${process.env.NEXT_PUBLIC_API_URL}/api/trips/${tripId}/events`), **never** through a Next.js API route proxy (Vercel serverless timeouts kill long-lived SSE streams).
- Because native browser `EventSource` cannot send custom `Authorization` headers, use `@microsoft/fetch-event-source` (or `fetch` streaming reader) with `Authorization: Bearer <jwt>`.
- **Envelope format (every SSE `data:` line is JSON):**
  ```json
  {
    "type": "sentinel_alert",
    "tripId": "<trip-uuid>",
    "timestamp": "2027-01-16T04:00:00Z",
    "payload": { ... }
  }
  ```
- **Event Types:**
  - `itinerary_updated`: emitted on stop create/update/delete/reorder/lock-toggle and rescue apply.
  - `sentinel_alert`: emitted when Sentinel detects `NO_GO` stops; `payload` is `AlertPayload` (includes `precomputedRescue` with all 4 options).
  - `rescue_trace`: live pipeline progress (`{ step, message }`) during `/rescue` generation.
  - `member_joined`: emitted when a new member joins via 6-char invite code (`{ memberId, displayName }`).
  - `expense_updated` / `settlement_updated`: reserved for Issue `#13` (Expense & Refund Ledger).

---

## 3. Upcoming Backend Endpoints (Open Issues)

- **Issue `#13` (PR #28 in review — Expense & Refund Ledger):**
  - `GET /api/trips/{tripId}/expenses` (full ledger: `budget`, `balances`, `expenses`, `settlements`)
  - `POST /api/trips/{tripId}/expenses`, `DELETE /api/trips/{tripId}/expenses/{expenseId}`
  - `POST /api/trips/{tripId}/stops/{stopId}/cancel` (`{ refunded, refundAmountMinor?, cancellationFeeMinor?, splitType?, splits?, reason? }`)
  - `GET /api/trips/{tripId}/settlements`, `PATCH /api/trips/{tripId}/settlements/{transferId}` (`{ status: "unpaid" | "pending_confirmation" | "paid" }`)
- **Issue `#18` (Undo Snapshots):**
  - `GET /api/trips/{tripId}/snapshots` & `POST /api/trips/{tripId}/snapshots/{version}/restore`

---

## 4. Copy-Pasteable TypeScript Types (`frontend/types/api.ts`)

```ts
export type StopCategory = "sightseeing" | "food" | "hotel" | "activity" | "transit";
export type StopEnvironment = "outdoor" | "category_inferred_indoor";
export type CostSource = "user" | "estimated_category_cost" | "free_osm";
export type StopStatus = "ok" | "disrupted" | "cancelled" | "swapped";
export type MemberRole = "owner" | "editor" | "viewer";
export type SentinelStopStatus = "GO" | "CAUTION" | "NO_GO";

export interface TripDTO {
  id: string;
  ownerUserId: string;
  title: string;
  destination: string;
  timezone: string;
  startDate: string; // YYYY-MM-DD
  endDate: string;   // YYYY-MM-DD
  currency: string;
  totalBudgetMinor: number; // integer paise
  inviteCode: string;
  createdAt: string;
  updatedAt: string;
}

export interface StopDTO {
  id: string;
  tripId: string;
  dayNumber: number;
  date: string; // YYYY-MM-DD
  orderIndex: number;
  externalPlaceId?: string;
  name: string;
  lat: number;
  lng: number;
  startTime: string; // HH:MM
  durationMins: number;
  category: StopCategory;
  environment: StopEnvironment;
  openingHoursRaw?: string;
  isLocked: boolean;
  currency: string;
  costSource: CostSource;
  estimatedCostMinor: number;
  actualCostMinor?: number;
  refundedAmountMinor?: number;
  status: StopStatus;
  disruptionReason?: string;
}

export interface TripDetailDTO extends TripDTO {
  stops: StopDTO[];
}

export interface TripMemberDTO {
  id: string;
  tripId: string;
  userId: string;
  displayName: string;
  upiId?: string;
  role: MemberRole;
  joinedViaCode: string;
}

export interface RescueOption {
  id: "budget" | "proximity" | "dayswap" | "skip";
  title: string;
  summary: string;
  budgetDeltaMinor: number;
  perPersonDeltaMinor: number[];
  transitDeltaMins: number;
  routeGeoJson?: GeoJSON.FeatureCollection;
  replacedStopIds: string[];
  newStops: StopDTO[];
  verifiedAt: string;
}

export interface RescueResponse {
  tripId: string;
  fallbackUsed: boolean;
  options: RescueOption[];
  verifiedAt: string;
}

export interface SentinelCheckResult {
  tripId: string;
  checkedAt: string;
  overallStatus: SentinelStopStatus;
  simulatedRain: boolean;
  noGoStopIds: string[];
  precomputedRescue?: RescueResponse;
  alertBroadcast: boolean;
}

export type SSEEventType =
  | "itinerary_updated"
  | "sentinel_alert"
  | "rescue_trace"
  | "expense_updated"
  | "settlement_updated"
  | "member_joined";

export interface SSEEvent<T = unknown> {
  type: SSEEventType;
  tripId: string;
  timestamp: string;
  payload?: T;
}
```
