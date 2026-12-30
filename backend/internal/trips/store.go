package trips

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/atharvasrivas/tripmate/backend/db/sqlc"
	"github.com/atharvasrivas/tripmate/backend/internal/auth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	inviteCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	inviteCodeLength   = 6
	maxInviteRetries   = 5
)

// PGStore persists trips and stops in Neon Postgres using sqlc-generated queries.
// It satisfies both Store and auth.MembershipLookup.
type PGStore struct {
	pool    *pgxpool.Pool
	queries *sqlc.Queries
}

// NewPGStore constructs a PGStore backed by the provided pgx pool.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{
		pool:    pool,
		queries: sqlc.New(pool),
	}
}

// GetTripMemberRole satisfies auth.MembershipLookup.
func (s *PGStore) GetTripMemberRole(ctx context.Context, tripID, userID string) (auth.Role, bool, error) {
	parsedTripID, err := parseUUID(tripID)
	if err != nil {
		return "", false, fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}
	roleStr, err := s.queries.GetTripMemberRole(ctx, sqlc.GetTripMemberRoleParams{
		TripID: parsedTripID,
		UserID: userID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		return "", false, err
	}
	return auth.Role(roleStr), true, nil
}

// CreateTrip creates a trip and inserts its creator as the trip owner atomically.
func (s *PGStore) CreateTrip(ctx context.Context, p CreateTripParams) (TripDTO, error) {
	startDate, err := toPGDate(p.StartDate)
	if err != nil {
		return TripDTO{}, err
	}
	endDate, err := toPGDate(p.EndDate)
	if err != nil {
		return TripDTO{}, err
	}

	var lastErr error
	for attempt := 0; attempt < maxInviteRetries; attempt++ {
		code, err := generateInviteCode()
		if err != nil {
			return TripDTO{}, err
		}

		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return TripDTO{}, err
		}
		qtx := s.queries.WithTx(tx)

		trip, err := qtx.CreateTrip(ctx, sqlc.CreateTripParams{
			OwnerUserID:      p.OwnerUserID,
			Title:            p.Title,
			Destination:      p.Destination,
			Timezone:         p.Timezone,
			StartDate:        startDate,
			EndDate:          endDate,
			Currency:         p.Currency,
			TotalBudgetMinor: p.TotalBudgetMinor,
			InviteCode:       code,
		})
		if err != nil {
			_ = tx.Rollback(ctx)
			if isUniqueViolation(err) {
				lastErr = err
				continue
			}
			return TripDTO{}, err
		}

		if _, err := qtx.InsertTripOwner(ctx, sqlc.InsertTripOwnerParams{
			TripID:        trip.ID,
			UserID:        p.OwnerUserID,
			DisplayName:   p.OwnerDisplayName,
			JoinedViaCode: code,
		}); err != nil {
			_ = tx.Rollback(ctx)
			return TripDTO{}, err
		}

		if err := tx.Commit(ctx); err != nil {
			return TripDTO{}, err
		}
		return tripToDTO(trip), nil
	}

	return TripDTO{}, fmt.Errorf("%w: could not allocate unique invite code: %v", ErrConflict, lastErr)
}

// ListTripsByUser returns all trips the given user belongs to.
func (s *PGStore) ListTripsByUser(ctx context.Context, userID string) ([]TripDTO, error) {
	rows, err := s.queries.ListTripsByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]TripDTO, 0, len(rows))
	for _, r := range rows {
		out = append(out, tripToDTO(r))
	}
	return out, nil
}

// GetTripByID returns a single trip by UUID.
func (s *PGStore) GetTripByID(ctx context.Context, tripID string) (TripDTO, error) {
	parsedTripID, err := parseUUID(tripID)
	if err != nil {
		return TripDTO{}, fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}
	row, err := s.queries.GetTripByID(ctx, parsedTripID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TripDTO{}, ErrNotFound
		}
		return TripDTO{}, err
	}
	return tripToDTO(row), nil
}

// UpdateTrip updates trip metadata fields.
func (s *PGStore) UpdateTrip(ctx context.Context, p UpdateTripParams) (TripDTO, error) {
	parsedTripID, err := parseUUID(p.TripID)
	if err != nil {
		return TripDTO{}, fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}
	startDate, err := toPGDate(p.StartDate)
	if err != nil {
		return TripDTO{}, err
	}
	endDate, err := toPGDate(p.EndDate)
	if err != nil {
		return TripDTO{}, err
	}

	row, err := s.queries.UpdateTrip(ctx, sqlc.UpdateTripParams{
		ID:               parsedTripID,
		Title:            p.Title,
		Destination:      p.Destination,
		Timezone:         p.Timezone,
		StartDate:        startDate,
		EndDate:          endDate,
		Currency:         p.Currency,
		TotalBudgetMinor: p.TotalBudgetMinor,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TripDTO{}, ErrNotFound
		}
		return TripDTO{}, err
	}
	return tripToDTO(row), nil
}

// DeleteTrip removes a trip by UUID.
func (s *PGStore) DeleteTrip(ctx context.Context, tripID string) error {
	parsedTripID, err := parseUUID(tripID)
	if err != nil {
		return fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}
	n, err := s.queries.DeleteTrip(ctx, parsedTripID)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListStopsByTrip returns all stops for a trip ordered by dayNumber and orderIndex.
func (s *PGStore) ListStopsByTrip(ctx context.Context, tripID string) ([]StopDTO, error) {
	parsedTripID, err := parseUUID(tripID)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}
	rows, err := s.queries.ListStopsByTrip(ctx, parsedTripID)
	if err != nil {
		return nil, err
	}
	out := make([]StopDTO, 0, len(rows))
	for _, r := range rows {
		out = append(out, stopToDTO(r))
	}
	return out, nil
}

// GetStopByID returns a single stop scoped to tripID.
func (s *PGStore) GetStopByID(ctx context.Context, tripID, stopID string) (StopDTO, error) {
	parsedTripID, err := parseUUID(tripID)
	if err != nil {
		return StopDTO{}, fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}
	parsedStopID, err := parseUUID(stopID)
	if err != nil {
		return StopDTO{}, fmt.Errorf("%w: invalid stopId", ErrInvalidInput)
	}
	row, err := s.queries.GetStopByID(ctx, sqlc.GetStopByIDParams{
		TripID: parsedTripID,
		ID:     parsedStopID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return StopDTO{}, ErrNotFound
		}
		return StopDTO{}, err
	}
	return stopToDTO(row), nil
}

// CreateStop inserts a new stop, auto-assigning orderIndex at the end of the day when omitted.
func (s *PGStore) CreateStop(ctx context.Context, p CreateStopParams) (StopDTO, error) {
	parsedTripID, err := parseUUID(p.TripID)
	if err != nil {
		return StopDTO{}, fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}
	dateVal, err := toPGDate(p.Date)
	if err != nil {
		return StopDTO{}, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return StopDTO{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := s.queries.WithTx(tx)

	var orderIndex int32
	if p.OrderIndex != nil {
		orderIndex = *p.OrderIndex
	} else {
		nextIdx, err := qtx.GetNextStopOrderIndex(ctx, sqlc.GetNextStopOrderIndexParams{
			TripID:    parsedTripID,
			DayNumber: p.DayNumber,
		})
		if err != nil {
			return StopDTO{}, err
		}
		orderIndex = nextIdx
	}

	row, err := qtx.CreateStop(ctx, sqlc.CreateStopParams{
		TripID:              parsedTripID,
		DayNumber:           p.DayNumber,
		Date:                dateVal,
		OrderIndex:          orderIndex,
		ExternalPlaceID:     toPGText(p.ExternalPlaceID),
		Name:                p.Name,
		Lat:                 p.Lat,
		Lng:                 p.Lng,
		StartTime:           p.StartTime,
		DurationMins:        p.DurationMins,
		Category:            p.Category,
		Environment:         p.Environment,
		OpeningHoursRaw:     toPGText(p.OpeningHoursRaw),
		IsLocked:            p.IsLocked,
		Currency:            p.Currency,
		CostSource:          p.CostSource,
		EstimatedCostMinor:  p.EstimatedCostMinor,
		ActualCostMinor:     toPGInt8(p.ActualCostMinor),
		RefundedAmountMinor: toPGInt8(p.RefundedAmountMinor),
		Status:              p.Status,
		DisruptionReason:    toPGText(p.DisruptionReason),
	})
	if err != nil {
		return StopDTO{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return StopDTO{}, err
	}
	return stopToDTO(row), nil
}

// UpdateStop replaces mutable fields of an existing stop scoped to tripID.
func (s *PGStore) UpdateStop(ctx context.Context, p UpdateStopParams) (StopDTO, error) {
	parsedTripID, err := parseUUID(p.TripID)
	if err != nil {
		return StopDTO{}, fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}
	parsedStopID, err := parseUUID(p.StopID)
	if err != nil {
		return StopDTO{}, fmt.Errorf("%w: invalid stopId", ErrInvalidInput)
	}
	dateVal, err := toPGDate(p.Date)
	if err != nil {
		return StopDTO{}, err
	}

	row, err := s.queries.UpdateStop(ctx, sqlc.UpdateStopParams{
		TripID:              parsedTripID,
		ID:                  parsedStopID,
		DayNumber:           p.DayNumber,
		Date:                dateVal,
		OrderIndex:          p.OrderIndex,
		ExternalPlaceID:     toPGText(p.ExternalPlaceID),
		Name:                p.Name,
		Lat:                 p.Lat,
		Lng:                 p.Lng,
		StartTime:           p.StartTime,
		DurationMins:        p.DurationMins,
		Category:            p.Category,
		Environment:         p.Environment,
		OpeningHoursRaw:     toPGText(p.OpeningHoursRaw),
		IsLocked:            p.IsLocked,
		Currency:            p.Currency,
		CostSource:          p.CostSource,
		EstimatedCostMinor:  p.EstimatedCostMinor,
		ActualCostMinor:     toPGInt8(p.ActualCostMinor),
		RefundedAmountMinor: toPGInt8(p.RefundedAmountMinor),
		Status:              p.Status,
		DisruptionReason:    toPGText(p.DisruptionReason),
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return StopDTO{}, ErrNotFound
		}
		return StopDTO{}, err
	}
	return stopToDTO(row), nil
}

// DeleteStop deletes a stop scoped to tripID.
func (s *PGStore) DeleteStop(ctx context.Context, tripID, stopID string) error {
	parsedTripID, err := parseUUID(tripID)
	if err != nil {
		return fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}
	parsedStopID, err := parseUUID(stopID)
	if err != nil {
		return fmt.Errorf("%w: invalid stopId", ErrInvalidInput)
	}
	n, err := s.queries.DeleteStop(ctx, sqlc.DeleteStopParams{
		TripID: parsedTripID,
		ID:     parsedStopID,
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateStopLock updates the is_locked flag for a single stop.
func (s *PGStore) UpdateStopLock(ctx context.Context, tripID, stopID string, isLocked bool) (StopDTO, error) {
	parsedTripID, err := parseUUID(tripID)
	if err != nil {
		return StopDTO{}, fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}
	parsedStopID, err := parseUUID(stopID)
	if err != nil {
		return StopDTO{}, fmt.Errorf("%w: invalid stopId", ErrInvalidInput)
	}
	row, err := s.queries.UpdateStopLock(ctx, sqlc.UpdateStopLockParams{
		TripID:   parsedTripID,
		ID:       parsedStopID,
		IsLocked: isLocked,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return StopDTO{}, ErrNotFound
		}
		return StopDTO{}, err
	}
	return stopToDTO(row), nil
}

// ReorderStops atomically updates dayNumber, orderIndex, and optional date for stops in a trip.
func (s *PGStore) ReorderStops(ctx context.Context, tripID string, items []ReorderStopItem) ([]StopDTO, error) {
	parsedTripID, err := parseUUID(tripID)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := s.queries.WithTx(tx)

	for _, item := range items {
		parsedStopID, err := parseUUID(item.StopID)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid stopId %q", ErrInvalidInput, item.StopID)
		}
		var dateVal pgtype.Date
		if item.Date != nil {
			dateVal, err = toPGDate(*item.Date)
			if err != nil {
				return nil, err
			}
		}
		if _, err := qtx.ReorderStop(ctx, sqlc.ReorderStopParams{
			TripID:     parsedTripID,
			ID:         parsedStopID,
			DayNumber:  item.DayNumber,
			OrderIndex: item.OrderIndex,
			Date:       dateVal,
		}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, fmt.Errorf("%w: stop %s not found in trip", ErrNotFound, item.StopID)
			}
			return nil, err
		}
	}

	rows, err := qtx.ListStopsByTrip(ctx, parsedTripID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	out := make([]StopDTO, 0, len(rows))
	for _, r := range rows {
		out = append(out, stopToDTO(r))
	}
	return out, nil
}

func tripToDTO(t sqlc.Trip) TripDTO {
	return TripDTO{
		ID:               t.ID.String(),
		OwnerUserID:      t.OwnerUserID,
		Title:            t.Title,
		Destination:      t.Destination,
		Timezone:         t.Timezone,
		StartDate:        fromPGDate(t.StartDate),
		EndDate:          fromPGDate(t.EndDate),
		Currency:         t.Currency,
		TotalBudgetMinor: t.TotalBudgetMinor,
		InviteCode:       t.InviteCode,
		CreatedAt:        fromPGTimestamptz(t.CreatedAt),
		UpdatedAt:        fromPGTimestamptz(t.UpdatedAt),
	}
}

func stopToDTO(s sqlc.Stop) StopDTO {
	return StopDTO{
		ID:                  s.ID.String(),
		TripID:              s.TripID.String(),
		DayNumber:           s.DayNumber,
		Date:                fromPGDate(s.Date),
		OrderIndex:          s.OrderIndex,
		ExternalPlaceID:     fromPGText(s.ExternalPlaceID),
		Name:                s.Name,
		Lat:                 s.Lat,
		Lng:                 s.Lng,
		StartTime:           s.StartTime,
		DurationMins:        s.DurationMins,
		Category:            s.Category,
		Environment:         s.Environment,
		OpeningHoursRaw:     fromPGText(s.OpeningHoursRaw),
		IsLocked:            s.IsLocked,
		Currency:            s.Currency,
		CostSource:          s.CostSource,
		EstimatedCostMinor:  s.EstimatedCostMinor,
		ActualCostMinor:     fromPGInt8(s.ActualCostMinor),
		RefundedAmountMinor: fromPGInt8(s.RefundedAmountMinor),
		Status:              s.Status,
		DisruptionReason:    fromPGText(s.DisruptionReason),
	}
}

func parseUUID(s string) (pgtype.UUID, error) {
	var id pgtype.UUID
	if err := id.Scan(s); err != nil || !id.Valid {
		return pgtype.UUID{}, errors.New("invalid uuid")
	}
	return id, nil
}

func toPGDate(s string) (pgtype.Date, error) {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return pgtype.Date{}, fmt.Errorf("%w: invalid date %q", ErrInvalidInput, s)
	}
	return pgtype.Date{Time: t, Valid: true}, nil
}

func fromPGDate(d pgtype.Date) string {
	if !d.Valid {
		return ""
	}
	return d.Time.Format("2006-01-02")
}

func fromPGTimestamptz(ts pgtype.Timestamptz) string {
	if !ts.Valid {
		return ""
	}
	return ts.Time.UTC().Format(time.RFC3339)
}

func toPGText(s *string) pgtype.Text {
	if s == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *s, Valid: true}
}

func fromPGText(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	v := t.String
	return &v
}

func toPGInt8(n *int64) pgtype.Int8 {
	if n == nil {
		return pgtype.Int8{}
	}
	return pgtype.Int8{Int64: *n, Valid: true}
}

func fromPGInt8(n pgtype.Int8) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func generateInviteCode() (string, error) {
	buf := make([]byte, inviteCodeLength)
	max := big.NewInt(int64(len(inviteCodeAlphabet)))
	for i := range buf {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		buf[i] = inviteCodeAlphabet[n.Int64()]
	}
	return string(buf), nil
}
