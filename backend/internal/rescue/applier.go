package rescue

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/atharvasrivas/tripmate/backend/db/sqlc"
	"github.com/atharvasrivas/tripmate/backend/internal/trips"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Applier atomically persists a validated RescueOption (delete replaced stops + insert new stops).
type Applier interface {
	ApplyRescueOption(ctx context.Context, tripID string, opt RescueOption) ([]trips.StopDTO, error)
}

// PGApplier applies a RescueOption inside a single Postgres transaction via pgxpool + sqlc.
type PGApplier struct {
	pool *pgxpool.Pool
}

// NewPGApplier constructs a transactional rescue applier backed by Neon Postgres.
func NewPGApplier(pool *pgxpool.Pool) *PGApplier {
	return &PGApplier{pool: pool}
}

// ApplyRescueOption re-validates lock invariants inside a transaction, deletes replaced stops,
// inserts new/rescheduled stops, and returns the updated itinerary atomically.
func (a *PGApplier) ApplyRescueOption(ctx context.Context, tripID string, opt RescueOption) ([]trips.StopDTO, error) {
	if a == nil || a.pool == nil {
		return nil, fmt.Errorf("rescue database pool not configured")
	}

	tripUUID, err := parseRescueUUID(tripID)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid tripId", trips.ErrInvalidInput)
	}

	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin rescue apply transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := sqlc.New(tx)

	currentRows, err := q.ListStopsByTrip(ctx, tripUUID)
	if err != nil {
		return nil, fmt.Errorf("list stops inside transaction: %w", err)
	}
	if err := ValidateApplyOption(opt, mapSQLCStops(currentRows)); err != nil {
		return nil, err
	}

	seenDelete := make(map[string]struct{}, len(opt.ReplacedStopIDs))
	for _, rawID := range opt.ReplacedStopIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if _, dup := seenDelete[id]; dup {
			continue
		}
		seenDelete[id] = struct{}{}

		stopUUID, err := parseRescueUUID(id)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid stopId %q", trips.ErrInvalidInput, id)
		}
		if _, err := q.DeleteStop(ctx, sqlc.DeleteStopParams{
			TripID: tripUUID,
			ID:     stopUUID,
		}); err != nil {
			return nil, fmt.Errorf("delete replaced stop %s: %w", id, err)
		}
	}

	for _, ns := range opt.NewStops {
		parsedDate, err := time.Parse("2006-01-02", strings.TrimSpace(ns.Date))
		if err != nil {
			return nil, fmt.Errorf("%w: invalid stop date %q", trips.ErrInvalidInput, ns.Date)
		}
		currency := strings.TrimSpace(ns.Currency)
		if currency == "" {
			currency = "INR"
		}
		costSource := strings.TrimSpace(ns.CostSource)
		if costSource == "" {
			costSource = "estimated_category_cost"
		}
		status := strings.TrimSpace(ns.Status)
		if status == "" {
			status = "swapped"
		}
		env := strings.TrimSpace(ns.Environment)
		if env == "" {
			env = "category_inferred_indoor"
		}
		cat := strings.TrimSpace(ns.Category)
		if cat == "" {
			cat = "sightseeing"
		}
		orderIdx := ns.OrderIndex
		if orderIdx < 0 {
			orderIdx = 0
		}

		if _, err := q.CreateStop(ctx, sqlc.CreateStopParams{
			TripID:              tripUUID,
			DayNumber:           ns.DayNumber,
			Date:                pgtype.Date{Time: parsedDate, Valid: true},
			OrderIndex:          orderIdx,
			ExternalPlaceID:     textPtrToPG(ns.ExternalPlaceID),
			Name:                strings.TrimSpace(ns.Name),
			Lat:                 ns.Lat,
			Lng:                 ns.Lng,
			StartTime:           strings.TrimSpace(ns.StartTime),
			DurationMins:        ns.DurationMins,
			Category:            cat,
			Environment:         env,
			OpeningHoursRaw:     textPtrToPG(ns.OpeningHoursRaw),
			IsLocked:            false,
			Currency:            currency,
			CostSource:          costSource,
			EstimatedCostMinor:  ns.EstimatedCostMinor,
			ActualCostMinor:     int64PtrToPG(ns.ActualCostMinor),
			RefundedAmountMinor: int64PtrToPG(ns.RefundedAmountMinor),
			Status:              status,
			DisruptionReason:    textPtrToPG(ns.DisruptionReason),
		}); err != nil {
			return nil, fmt.Errorf("create replacement stop %q: %w", ns.Name, err)
		}
	}

	updatedRows, err := q.ListStopsByTrip(ctx, tripUUID)
	if err != nil {
		return nil, fmt.Errorf("list updated stops: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit rescue apply transaction: %w", err)
	}

	return mapSQLCStops(updatedRows), nil
}

func parseRescueUUID(raw string) (pgtype.UUID, error) {
	var id pgtype.UUID
	if err := id.Scan(strings.TrimSpace(raw)); err != nil || !id.Valid {
		return pgtype.UUID{}, fmt.Errorf("invalid uuid")
	}
	return id, nil
}

func textPtrToPG(s *string) pgtype.Text {
	if s == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *s, Valid: true}
}

func int64PtrToPG(v *int64) pgtype.Int8 {
	if v == nil {
		return pgtype.Int8{}
	}
	return pgtype.Int8{Int64: *v, Valid: true}
}

func mapSQLCStops(rows []sqlc.Stop) []trips.StopDTO {
	out := make([]trips.StopDTO, 0, len(rows))
	for _, r := range rows {
		dto := trips.StopDTO{
			ID:                 r.ID.String(),
			TripID:             r.TripID.String(),
			DayNumber:          r.DayNumber,
			Date:               r.Date.Time.Format("2006-01-02"),
			OrderIndex:         r.OrderIndex,
			Name:               r.Name,
			Lat:                r.Lat,
			Lng:                r.Lng,
			StartTime:          r.StartTime,
			DurationMins:       r.DurationMins,
			Category:           r.Category,
			Environment:        r.Environment,
			IsLocked:           r.IsLocked,
			Currency:           r.Currency,
			CostSource:         r.CostSource,
			EstimatedCostMinor: r.EstimatedCostMinor,
			Status:             r.Status,
		}
		if r.ExternalPlaceID.Valid {
			v := r.ExternalPlaceID.String
			dto.ExternalPlaceID = &v
		}
		if r.OpeningHoursRaw.Valid {
			v := r.OpeningHoursRaw.String
			dto.OpeningHoursRaw = &v
		}
		if r.ActualCostMinor.Valid {
			v := r.ActualCostMinor.Int64
			dto.ActualCostMinor = &v
		}
		if r.RefundedAmountMinor.Valid {
			v := r.RefundedAmountMinor.Int64
			dto.RefundedAmountMinor = &v
		}
		if r.DisruptionReason.Valid {
			v := r.DisruptionReason.String
			dto.DisruptionReason = &v
		}
		out = append(out, dto)
	}
	return out
}
