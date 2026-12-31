package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
)

type demoStop struct {
	DayNumber          int
	Date               string
	OrderIndex         int
	Name               string
	Lat                float64
	Lng                float64
	StartTime          string
	DurationMins       int
	Category           string
	Environment        string
	OpeningHoursRaw    *string
	IsLocked           bool
	CostSource         string
	EstimatedCostMinor int64
}

func strPtr(s string) *string { return &s }

func main() {
	_ = godotenv.Load()

	defaultOwner := strings.TrimSpace(os.Getenv("DEMO_OWNER_USER_ID"))
	if defaultOwner == "" {
		defaultOwner = "demo_rahul_01"
	}

	ownerUserID := flag.String("owner-user-id", defaultOwner, "Better Auth user_id for Rahul (demo trip owner)")
	inviteCode := flag.String("invite-code", "UBUD02", "Dedicated 6-char invite code for the Ubud Day-2 demo trip")
	reset := flag.Bool("reset", true, "Delete and recreate only the existing trip matching --invite-code")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dbURL == "" {
		logger.Error("DATABASE_URL is required in environment or backend/.env")
		os.Exit(1)
	}

	code := strings.ToUpper(strings.TrimSpace(*inviteCode))
	if len(code) != 6 {
		logger.Error("invite-code must be exactly 6 characters", "invite_code", code)
		os.Exit(1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		logger.Error("failed to connect to Neon Postgres", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	tripID, err := seedUbudDemo(ctx, pool, strings.TrimSpace(*ownerUserID), code, *reset)
	if err != nil {
		logger.Error("demo seed failed", "error", err)
		os.Exit(1)
	}

	fmt.Printf("\nTripMate Ubud Day-2 Demo Seed Ready!\n")
	fmt.Printf("  Trip ID:     %s\n", tripID)
	fmt.Printf("  Invite Code: %s\n", code)
	fmt.Printf("  Owner ID:    %s (Rahul)\n", strings.TrimSpace(*ownerUserID))
	fmt.Printf("  Members:     Rahul (owner), Tina (editor), Anjali (editor)\n")
	fmt.Printf("  Day 2 Stops: Tegalalang Rice Terrace (outdoor, unlocked, ₹650), Campuhan Ridge Walk (outdoor, unlocked, ₹0), Pre-booked Sunset Dinner (19:00, indoor, LOCKED, ₹3,000)\n\n")
}

func seedUbudDemo(ctx context.Context, pool *pgxpool.Pool, ownerUserID, inviteCode string, reset bool) (string, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if reset {
		// Scoped strictly to this dedicated demo invite_code; never touches real user trips.
		if _, err := tx.Exec(ctx, `DELETE FROM trips WHERE invite_code = $1`, inviteCode); err != nil {
			return "", fmt.Errorf("reset existing demo trip: %w", err)
		}
	}

	var tripID string
	err = tx.QueryRow(ctx, `
		INSERT INTO trips (
			owner_user_id, title, destination, timezone,
			start_date, end_date, currency, total_budget_minor, invite_code
		) VALUES (
			$1, 'Bali 5-Day Trip (Ubud Demo)', 'Ubud, Bali', 'Asia/Makassar',
			'2027-01-15', '2027-01-19', 'INR', 12000000, $2
		)
		RETURNING id::text
	`, ownerUserID, inviteCode).Scan(&tripID)
	if err != nil {
		return "", fmt.Errorf("insert demo trip: %w", err)
	}

	members := []struct {
		userID string
		name   string
		upi    string
		role   string
	}{
		{ownerUserID, "Rahul", "rahul@okaxis", "owner"},
		{"demo_tina_02", "Tina", "tina@okhdfcbank", "editor"},
		{"demo_anjali_03", "Anjali", "anjali@okicici", "editor"},
	}
	for _, m := range members {
		if _, err := tx.Exec(ctx, `
			INSERT INTO trip_members (trip_id, user_id, display_name, upi_id, role, joined_via_code)
			VALUES ($1::uuid, $2, $3, $4, $5, $6)
		`, tripID, m.userID, m.name, m.upi, m.role, inviteCode); err != nil {
			return "", fmt.Errorf("insert member %s: %w", m.name, err)
		}
	}

	stops := []demoStop{
		{
			DayNumber:          1,
			Date:               "2027-01-15",
			OrderIndex:         0,
			Name:               "Ubud Royal Palace",
			Lat:                -8.5069,
			Lng:                115.2625,
			StartTime:          "10:00",
			DurationMins:       90,
			Category:           "sightseeing",
			Environment:        "outdoor",
			OpeningHoursRaw:    strPtr("Mo-Su 08:00-19:00"),
			IsLocked:           false,
			CostSource:         "free_osm",
			EstimatedCostMinor: 0,
		},
		{
			DayNumber:          2,
			Date:               "2027-01-16",
			OrderIndex:         0,
			Name:               "Tegalalang Rice Terrace",
			Lat:                -8.4312,
			Lng:                115.2793,
			StartTime:          "09:00",
			DurationMins:       210,
			Category:           "sightseeing",
			Environment:        "outdoor",
			OpeningHoursRaw:    strPtr("Mo-Su 08:00-18:00"),
			IsLocked:           false,
			CostSource:         "user",
			EstimatedCostMinor: 65000, // ₹650
		},
		{
			DayNumber:          2,
			Date:               "2027-01-16",
			OrderIndex:         1,
			Name:               "Campuhan Ridge Walk",
			Lat:                -8.5036,
			Lng:                115.2547,
			StartTime:          "14:30",
			DurationMins:       120,
			Category:           "sightseeing",
			Environment:        "outdoor",
			OpeningHoursRaw:    strPtr("24/7"),
			IsLocked:           false,
			CostSource:         "free_osm",
			EstimatedCostMinor: 0,
		},
		{
			DayNumber:          2,
			Date:               "2027-01-16",
			OrderIndex:         2,
			Name:               "Pre-booked Sunset Dinner",
			Lat:                -8.5082,
			Lng:                115.2654,
			StartTime:          "19:00",
			DurationMins:       120,
			Category:           "food",
			Environment:        "category_inferred_indoor",
			OpeningHoursRaw:    strPtr("Mo-Su 17:00-23:00"),
			IsLocked:           true,
			CostSource:         "user",
			EstimatedCostMinor: 300000, // ₹3,000
		},
	}

	for _, s := range stops {
		if _, err := tx.Exec(ctx, `
			INSERT INTO stops (
				trip_id, day_number, date, order_index, name, lat, lng,
				start_time, duration_mins, category, environment, opening_hours_raw,
				is_locked, currency, cost_source, estimated_cost_minor, status
			) VALUES (
				$1::uuid, $2, $3::date, $4, $5, $6, $7,
				$8, $9, $10, $11, $12,
				$13, 'INR', $14, $15, 'ok'
			)
		`, tripID, s.DayNumber, s.Date, s.OrderIndex, s.Name, s.Lat, s.Lng,
			s.StartTime, s.DurationMins, s.Category, s.Environment, s.OpeningHoursRaw,
			s.IsLocked, s.CostSource, s.EstimatedCostMinor); err != nil {
			return "", fmt.Errorf("insert stop %q: %w", s.Name, err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("commit tx: %w", err)
	}
	return tripID, nil
}
