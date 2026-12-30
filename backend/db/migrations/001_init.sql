-- TripMate initial domain schema for Neon Postgres.
-- Note: Better Auth owns user/session/account/verification/jwks tables in the same database.
-- trip_members.user_id and trips.owner_user_id store Better Auth's text user.id values.

CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE IF NOT EXISTS trips (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_user_id TEXT NOT NULL,
    title TEXT NOT NULL,
    destination TEXT NOT NULL,
    timezone TEXT NOT NULL DEFAULT 'UTC',
    start_date DATE NOT NULL,
    end_date DATE NOT NULL,
    currency TEXT NOT NULL DEFAULT 'INR',
    total_budget_minor BIGINT NOT NULL DEFAULT 0 CHECK (total_budget_minor >= 0),
    invite_code TEXT NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (end_date >= start_date)
);

CREATE TABLE IF NOT EXISTS trip_members (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    trip_id UUID NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL,
    display_name TEXT NOT NULL,
    upi_id TEXT,
    role TEXT NOT NULL CHECK (role IN ('owner', 'editor', 'viewer')),
    joined_via_code TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (trip_id, user_id)
);

CREATE TABLE IF NOT EXISTS stops (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    trip_id UUID NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
    day_number INTEGER NOT NULL CHECK (day_number >= 1),
    date DATE NOT NULL,
    order_index INTEGER NOT NULL CHECK (order_index >= 0),
    external_place_id TEXT,
    name TEXT NOT NULL,
    lat DOUBLE PRECISION NOT NULL,
    lng DOUBLE PRECISION NOT NULL,
    start_time TEXT NOT NULL,
    duration_mins INTEGER NOT NULL CHECK (duration_mins > 0),
    category TEXT NOT NULL CHECK (category IN ('sightseeing', 'food', 'hotel', 'activity', 'transit')),
    environment TEXT NOT NULL CHECK (environment IN ('outdoor', 'category_inferred_indoor')),
    opening_hours_raw TEXT,
    is_locked BOOLEAN NOT NULL DEFAULT FALSE,
    currency TEXT NOT NULL DEFAULT 'INR',
    cost_source TEXT NOT NULL DEFAULT 'estimated_category_cost' CHECK (cost_source IN ('user', 'estimated_category_cost', 'free_osm')),
    estimated_cost_minor BIGINT NOT NULL DEFAULT 0 CHECK (estimated_cost_minor >= 0),
    actual_cost_minor BIGINT CHECK (actual_cost_minor >= 0),
    refunded_amount_minor BIGINT CHECK (refunded_amount_minor >= 0),
    status TEXT NOT NULL DEFAULT 'ok' CHECK (status IN ('ok', 'disrupted', 'cancelled', 'swapped')),
    disruption_reason TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS expenses (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    trip_id UUID NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
    stop_id UUID REFERENCES stops(id) ON DELETE SET NULL,
    paid_by_member_id UUID NOT NULL REFERENCES trip_members(id) ON DELETE RESTRICT,
    title TEXT NOT NULL,
    type TEXT NOT NULL CHECK (type IN ('spend', 'refund', 'cancellation_fee')),
    amount_minor BIGINT NOT NULL CHECK (amount_minor > 0),
    currency TEXT NOT NULL DEFAULT 'INR',
    split_type TEXT NOT NULL CHECK (split_type IN ('equal', 'exact', 'percentage')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS expense_splits (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    expense_id UUID NOT NULL REFERENCES expenses(id) ON DELETE CASCADE,
    member_id UUID NOT NULL REFERENCES trip_members(id) ON DELETE RESTRICT,
    share_minor BIGINT NOT NULL CHECK (share_minor >= 0),
    percentage DOUBLE PRECISION CHECK (percentage >= 0 AND percentage <= 100),
    UNIQUE (expense_id, member_id)
);

CREATE TABLE IF NOT EXISTS settlement_transfers (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    trip_id UUID NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
    from_member_id UUID NOT NULL REFERENCES trip_members(id) ON DELETE RESTRICT,
    to_member_id UUID NOT NULL REFERENCES trip_members(id) ON DELETE RESTRICT,
    amount_minor BIGINT NOT NULL CHECK (amount_minor > 0),
    status TEXT NOT NULL DEFAULT 'unpaid' CHECK (status IN ('unpaid', 'pending_confirmation', 'paid')),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (from_member_id <> to_member_id)
);

CREATE TABLE IF NOT EXISTS trip_snapshots (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    trip_id UUID NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
    version INTEGER NOT NULL CHECK (version >= 1),
    reason TEXT NOT NULL,
    stops_json JSONB NOT NULL,
    created_by_user_id TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (trip_id, version)
);

CREATE INDEX IF NOT EXISTS idx_trips_owner_user_id ON trips (owner_user_id);
CREATE INDEX IF NOT EXISTS idx_trip_members_user_id ON trip_members (user_id);
CREATE INDEX IF NOT EXISTS idx_stops_trip_day_order ON stops (trip_id, day_number, order_index);
CREATE INDEX IF NOT EXISTS idx_expenses_trip_created ON expenses (trip_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_expenses_stop_id ON expenses (stop_id) WHERE stop_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_expense_splits_member_id ON expense_splits (member_id);
CREATE INDEX IF NOT EXISTS idx_settlement_transfers_trip_id ON settlement_transfers (trip_id);
CREATE INDEX IF NOT EXISTS idx_trip_snapshots_trip_version ON trip_snapshots (trip_id, version DESC);
