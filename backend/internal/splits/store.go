package splits

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/atharvasrivas/tripmate/backend/db/sqlc"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store defines persistence operations for expenses, stop cancellations, and settlements.
type Store interface {
	GetLedger(ctx context.Context, tripID string) (LedgerResponse, error)
	CreateExpense(ctx context.Context, tripID string, req CreateExpenseRequest) (ExpenseDTO, error)
	DeleteExpense(ctx context.Context, tripID, expenseID string) error
	CancelStop(ctx context.Context, tripID, stopID, actingUserID string, req CancelStopRequest) (CancelStopResponse, error)
	ListSettlements(ctx context.Context, tripID string) ([]SettlementTransferDTO, error)
	UpdateSettlementStatus(ctx context.Context, tripID, transferID string, status TransferStatus) (SettlementTransferDTO, error)
}

// PGStore persists expenses and settlements in Neon Postgres using sqlc queries.
type PGStore struct {
	pool    *pgxpool.Pool
	queries *sqlc.Queries
}

// NewPGStore creates a PGStore backed by the provided pgx pool.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{
		pool:    pool,
		queries: sqlc.New(pool),
	}
}

func (s *PGStore) GetLedger(ctx context.Context, tripID string) (LedgerResponse, error) {
	parsedTripID, err := parseUUID(tripID)
	if err != nil {
		return LedgerResponse{}, fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}
	return buildLedger(ctx, s.queries, parsedTripID)
}

func (s *PGStore) CreateExpense(ctx context.Context, tripID string, req CreateExpenseRequest) (ExpenseDTO, error) {
	parsedTripID, err := parseUUID(tripID)
	if err != nil {
		return ExpenseDTO{}, fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ExpenseDTO{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	qtx := s.queries.WithTx(tx)
	trip, err := qtx.GetTripByID(ctx, parsedTripID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ExpenseDTO{}, ErrNotFound
		}
		return ExpenseDTO{}, err
	}

	members, err := qtx.ListTripMembers(ctx, parsedTripID)
	if err != nil {
		return ExpenseDTO{}, err
	}
	memberIDs := make([]string, len(members))
	memberMap := make(map[string]struct{}, len(members))
	for i, m := range members {
		id := uuidString(m.ID)
		memberIDs[i] = id
		memberMap[id] = struct{}{}
	}

	if _, ok := memberMap[strings.TrimSpace(req.PaidByMemberID)]; !ok {
		return ExpenseDTO{}, fmt.Errorf("%w: paidByMemberId does not belong to trip", ErrInvalidInput)
	}

	currency := strings.TrimSpace(req.Currency)
	if currency == "" {
		currency = trip.Currency
	}

	created, err := insertExpenseTx(ctx, qtx, parsedTripID, currency, req, memberIDs)
	if err != nil {
		return ExpenseDTO{}, err
	}

	if err := recomputeSettlementsTx(ctx, qtx, parsedTripID, memberIDs); err != nil {
		return ExpenseDTO{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return ExpenseDTO{}, err
	}
	return created, nil
}

func (s *PGStore) DeleteExpense(ctx context.Context, tripID, expenseID string) error {
	parsedTripID, err := parseUUID(tripID)
	if err != nil {
		return fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}
	parsedExpenseID, err := parseUUID(expenseID)
	if err != nil {
		return fmt.Errorf("%w: invalid expenseId", ErrInvalidInput)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	qtx := s.queries.WithTx(tx)
	rows, err := qtx.DeleteExpense(ctx, sqlc.DeleteExpenseParams{
		TripID: parsedTripID,
		ID:     parsedExpenseID,
	})
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrNotFound
	}

	members, err := qtx.ListTripMembers(ctx, parsedTripID)
	if err != nil {
		return err
	}
	memberIDs := make([]string, len(members))
	for i, m := range members {
		memberIDs[i] = uuidString(m.ID)
	}
	if err := recomputeSettlementsTx(ctx, qtx, parsedTripID, memberIDs); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

func (s *PGStore) CancelStop(ctx context.Context, tripID, stopID, actingUserID string, req CancelStopRequest) (CancelStopResponse, error) {
	parsedTripID, err := parseUUID(tripID)
	if err != nil {
		return CancelStopResponse{}, fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}
	parsedStopID, err := parseUUID(stopID)
	if err != nil {
		return CancelStopResponse{}, fmt.Errorf("%w: invalid stopId", ErrInvalidInput)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return CancelStopResponse{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	qtx := s.queries.WithTx(tx)
	trip, err := qtx.GetTripByID(ctx, parsedTripID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return CancelStopResponse{}, ErrNotFound
		}
		return CancelStopResponse{}, err
	}

	stop, err := qtx.GetStopByID(ctx, sqlc.GetStopByIDParams{
		TripID: parsedTripID,
		ID:     parsedStopID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return CancelStopResponse{}, ErrNotFound
		}
		return CancelStopResponse{}, err
	}
	if stop.Status == "cancelled" {
		return CancelStopResponse{}, fmt.Errorf("%w: stop is already cancelled", ErrConflict)
	}

	members, err := qtx.ListTripMembers(ctx, parsedTripID)
	if err != nil {
		return CancelStopResponse{}, err
	}
	memberIDs := make([]string, len(members))
	memberMap := make(map[string]struct{}, len(members))
	var actingMemberID string
	for i, m := range members {
		id := uuidString(m.ID)
		memberIDs[i] = id
		memberMap[id] = struct{}{}
		if m.UserID == actingUserID {
			actingMemberID = id
		}
	}

	paidByMemberID := strings.TrimSpace(req.PaidByMemberID)
	if paidByMemberID == "" {
		paidByMemberID = actingMemberID
	}
	if _, ok := memberMap[paidByMemberID]; !ok {
		return CancelStopResponse{}, fmt.Errorf("%w: paidByMemberId does not belong to trip", ErrInvalidInput)
	}

	splitType := req.SplitType
	if splitType == "" {
		splitType = SplitEqual
	}

	baseCost := stop.EstimatedCostMinor
	if stop.ActualCostMinor.Valid && stop.ActualCostMinor.Int64 > 0 {
		baseCost = stop.ActualCostMinor.Int64
	}

	var refundMinor int64
	var feeMinor int64
	if req.Refunded {
		if req.RefundAmountMinor != nil {
			if *req.RefundAmountMinor < 0 {
				return CancelStopResponse{}, fmt.Errorf("%w: refundAmountMinor cannot be negative", ErrInvalidInput)
			}
			refundMinor = *req.RefundAmountMinor
		} else {
			refundMinor = baseCost
		}
		if req.CancellationFeeMinor != nil {
			if *req.CancellationFeeMinor < 0 {
				return CancelStopResponse{}, fmt.Errorf("%w: cancellationFeeMinor cannot be negative", ErrInvalidInput)
			}
			feeMinor = *req.CancellationFeeMinor
		}
	} else {
		if req.CancellationFeeMinor != nil {
			if *req.CancellationFeeMinor < 0 {
				return CancelStopResponse{}, fmt.Errorf("%w: cancellationFeeMinor cannot be negative", ErrInvalidInput)
			}
			feeMinor = *req.CancellationFeeMinor
		} else {
			feeMinor = baseCost
		}
	}

	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "cancelled by user"
	}

	updatedStop, err := qtx.CancelStop(ctx, sqlc.CancelStopParams{
		TripID:              parsedTripID,
		ID:                  parsedStopID,
		RefundedAmountMinor: pgtype.Int8{Int64: refundMinor, Valid: true},
		DisruptionReason:    pgtype.Text{String: reason, Valid: true},
	})
	if err != nil {
		return CancelStopResponse{}, err
	}

	currency := stop.Currency
	if currency == "" {
		currency = trip.Currency
	}
	stopIDStr := uuidString(updatedStop.ID)

	var createdExpenses []ExpenseDTO
	if refundMinor > 0 {
		exp, err := insertExpenseTx(ctx, qtx, parsedTripID, currency, CreateExpenseRequest{
			StopID:         &stopIDStr,
			PaidByMemberID: paidByMemberID,
			Title:          "Refund: " + updatedStop.Name,
			Type:           ExpenseRefund,
			AmountMinor:    refundMinor,
			Currency:       currency,
			SplitType:      splitType,
			Splits:         req.Splits,
		}, memberIDs)
		if err != nil {
			return CancelStopResponse{}, err
		}
		createdExpenses = append(createdExpenses, exp)
	}
	if feeMinor > 0 {
		exp, err := insertExpenseTx(ctx, qtx, parsedTripID, currency, CreateExpenseRequest{
			StopID:         &stopIDStr,
			PaidByMemberID: paidByMemberID,
			Title:          "Cancellation fee: " + updatedStop.Name,
			Type:           ExpenseCancellationFee,
			AmountMinor:    feeMinor,
			Currency:       currency,
			SplitType:      splitType,
			Splits:         req.Splits,
		}, memberIDs)
		if err != nil {
			return CancelStopResponse{}, err
		}
		createdExpenses = append(createdExpenses, exp)
	}

	if err := recomputeSettlementsTx(ctx, qtx, parsedTripID, memberIDs); err != nil {
		return CancelStopResponse{}, err
	}

	ledger, err := buildLedger(ctx, qtx, parsedTripID)
	if err != nil {
		return CancelStopResponse{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return CancelStopResponse{}, err
	}

	stopDTO := CancelledStopDTO{
		ID:     uuidString(updatedStop.ID),
		TripID: uuidString(updatedStop.TripID),
		Name:   updatedStop.Name,
		Status: updatedStop.Status,
	}
	if updatedStop.RefundedAmountMinor.Valid {
		v := updatedStop.RefundedAmountMinor.Int64
		stopDTO.RefundedAmountMinor = &v
	}
	if updatedStop.DisruptionReason.Valid {
		v := updatedStop.DisruptionReason.String
		stopDTO.DisruptionReason = &v
	}

	return CancelStopResponse{
		Stop:        stopDTO,
		Expenses:    createdExpenses,
		Budget:      ledger.Budget,
		Settlements: ledger.Settlements,
	}, nil
}

func (s *PGStore) ListSettlements(ctx context.Context, tripID string) ([]SettlementTransferDTO, error) {
	parsedTripID, err := parseUUID(tripID)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}
	rows, err := s.queries.ListSettlementTransfersByTrip(ctx, parsedTripID)
	if err != nil {
		return nil, err
	}
	out := make([]SettlementTransferDTO, len(rows))
	for i, r := range rows {
		out[i] = toSettlementDTO(r)
	}
	return out, nil
}

func (s *PGStore) UpdateSettlementStatus(ctx context.Context, tripID, transferID string, next TransferStatus) (SettlementTransferDTO, error) {
	parsedTripID, err := parseUUID(tripID)
	if err != nil {
		return SettlementTransferDTO{}, fmt.Errorf("%w: invalid tripId", ErrInvalidInput)
	}
	parsedTransferID, err := parseUUID(transferID)
	if err != nil {
		return SettlementTransferDTO{}, fmt.Errorf("%w: invalid transferId", ErrInvalidInput)
	}

	existing, err := s.queries.GetSettlementTransferByID(ctx, sqlc.GetSettlementTransferByIDParams{
		TripID: parsedTripID,
		ID:     parsedTransferID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SettlementTransferDTO{}, ErrNotFound
		}
		return SettlementTransferDTO{}, err
	}

	if err := ValidateTransferStatusTransition(TransferStatus(existing.Status), next); err != nil {
		return SettlementTransferDTO{}, err
	}

	updated, err := s.queries.UpdateSettlementTransferStatus(ctx, sqlc.UpdateSettlementTransferStatusParams{
		TripID: parsedTripID,
		ID:     parsedTransferID,
		Status: string(next),
	})
	if err != nil {
		return SettlementTransferDTO{}, err
	}
	return toSettlementDTO(updated), nil
}

func insertExpenseTx(
	ctx context.Context,
	q *sqlc.Queries,
	tripID pgtype.UUID,
	currency string,
	req CreateExpenseRequest,
	memberIDs []string,
) (ExpenseDTO, error) {
	title := strings.TrimSpace(req.Title)
	if title == "" {
		return ExpenseDTO{}, fmt.Errorf("%w: title is required", ErrInvalidInput)
	}
	switch req.Type {
	case ExpenseSpend, ExpenseRefund, ExpenseCancellationFee:
	default:
		return ExpenseDTO{}, fmt.Errorf("%w: invalid expense type %q", ErrInvalidInput, req.Type)
	}

	calculatedSplits, err := CalculateSplits(req.AmountMinor, req.SplitType, req.Splits, memberIDs)
	if err != nil {
		return ExpenseDTO{}, err
	}

	paidByUUID, err := parseUUID(req.PaidByMemberID)
	if err != nil {
		return ExpenseDTO{}, fmt.Errorf("%w: invalid paidByMemberId", ErrInvalidInput)
	}

	var stopUUID pgtype.UUID
	if req.StopID != nil && strings.TrimSpace(*req.StopID) != "" {
		stopUUID, err = parseUUID(*req.StopID)
		if err != nil {
			return ExpenseDTO{}, fmt.Errorf("%w: invalid stopId", ErrInvalidInput)
		}
	}

	expRow, err := q.CreateExpense(ctx, sqlc.CreateExpenseParams{
		TripID:         tripID,
		StopID:         stopUUID,
		PaidByMemberID: paidByUUID,
		Title:          title,
		Type:           string(req.Type),
		AmountMinor:    req.AmountMinor,
		Currency:       currency,
		SplitType:      string(req.SplitType),
	})
	if err != nil {
		return ExpenseDTO{}, err
	}

	for _, sp := range calculatedSplits {
		memberUUID, err := parseUUID(sp.MemberID)
		if err != nil {
			return ExpenseDTO{}, err
		}
		var pct pgtype.Float8
		if sp.Percentage != nil {
			pct = pgtype.Float8{Float64: *sp.Percentage, Valid: true}
		}
		if _, err := q.CreateExpenseSplit(ctx, sqlc.CreateExpenseSplitParams{
			ExpenseID:  expRow.ID,
			MemberID:   memberUUID,
			ShareMinor: sp.ShareMinor,
			Percentage: pct,
		}); err != nil {
			return ExpenseDTO{}, err
		}
	}

	return toExpenseDTO(expRow, calculatedSplits), nil
}

func recomputeSettlementsTx(ctx context.Context, q *sqlc.Queries, tripID pgtype.UUID, memberIDs []string) error {
	expenses, err := loadExpensesWithSplits(ctx, q, tripID)
	if err != nil {
		return err
	}
	balances := ComputeMemberBalances(memberIDs, expenses)
	suggestions := ComputeMinimumTransfers(balances)

	if err := q.DeleteSettlementTransfersByTrip(ctx, tripID); err != nil {
		return err
	}

	for _, sug := range suggestions {
		fromUUID, err := parseUUID(sug.FromMemberID)
		if err != nil {
			return err
		}
		toUUID, err := parseUUID(sug.ToMemberID)
		if err != nil {
			return err
		}
		if _, err := q.CreateSettlementTransfer(ctx, sqlc.CreateSettlementTransferParams{
			TripID:       tripID,
			FromMemberID: fromUUID,
			ToMemberID:   toUUID,
			AmountMinor:  sug.AmountMinor,
			Status:       string(TransferUnpaid),
		}); err != nil {
			return err
		}
	}
	return nil
}

func buildLedger(ctx context.Context, q *sqlc.Queries, tripID pgtype.UUID) (LedgerResponse, error) {
	trip, err := q.GetTripByID(ctx, tripID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return LedgerResponse{}, ErrNotFound
		}
		return LedgerResponse{}, err
	}

	members, err := q.ListTripMembers(ctx, tripID)
	if err != nil {
		return LedgerResponse{}, err
	}
	memberIDs := make([]string, len(members))
	for i, m := range members {
		memberIDs[i] = uuidString(m.ID)
	}

	expenses, err := loadExpensesWithSplits(ctx, q, tripID)
	if err != nil {
		return LedgerResponse{}, err
	}

	settlementRows, err := q.ListSettlementTransfersByTrip(ctx, tripID)
	if err != nil {
		return LedgerResponse{}, err
	}
	settlements := make([]SettlementTransferDTO, len(settlementRows))
	for i, r := range settlementRows {
		settlements[i] = toSettlementDTO(r)
	}

	netMap := ComputeMemberBalances(memberIDs, expenses)
	balances := make([]MemberBalance, len(members))
	for i, m := range members {
		id := uuidString(m.ID)
		balances[i] = MemberBalance{
			MemberID:        id,
			DisplayName:     m.DisplayName,
			UpiID:           m.UpiID.String,
			NetBalanceMinor: netMap[id],
		}
	}

	return LedgerResponse{
		Budget:      ComputeBudgetSummary(trip.Currency, trip.TotalBudgetMinor, expenses),
		Balances:    balances,
		Expenses:    expenses,
		Settlements: settlements,
	}, nil
}

func loadExpensesWithSplits(ctx context.Context, q *sqlc.Queries, tripID pgtype.UUID) ([]ExpenseDTO, error) {
	expRows, err := q.ListExpensesByTrip(ctx, tripID)
	if err != nil {
		return nil, err
	}
	splitRows, err := q.ListExpenseSplitsByTrip(ctx, tripID)
	if err != nil {
		return nil, err
	}

	splitsByExp := make(map[string][]ExpenseSplitDTO, len(expRows))
	for _, sr := range splitRows {
		expID := uuidString(sr.ExpenseID)
		dto := ExpenseSplitDTO{
			MemberID:   uuidString(sr.MemberID),
			ShareMinor: sr.ShareMinor,
		}
		if sr.Percentage.Valid {
			v := sr.Percentage.Float64
			dto.Percentage = &v
		}
		splitsByExp[expID] = append(splitsByExp[expID], dto)
	}

	out := make([]ExpenseDTO, len(expRows))
	for i, e := range expRows {
		expID := uuidString(e.ID)
		out[i] = toExpenseDTO(e, splitsByExp[expID])
	}
	return out, nil
}

func toExpenseDTO(e sqlc.Expense, splits []ExpenseSplitDTO) ExpenseDTO {
	dto := ExpenseDTO{
		ID:             uuidString(e.ID),
		TripID:         uuidString(e.TripID),
		PaidByMemberID: uuidString(e.PaidByMemberID),
		Title:          e.Title,
		Type:           ExpenseType(e.Type),
		AmountMinor:    e.AmountMinor,
		Currency:       e.Currency,
		SplitType:      SplitType(e.SplitType),
		Splits:         splits,
		CreatedAt:      e.CreatedAt.Time,
	}
	if e.StopID.Valid {
		s := uuidString(e.StopID)
		dto.StopID = &s
	}
	return dto
}

func toSettlementDTO(s sqlc.SettlementTransfer) SettlementTransferDTO {
	return SettlementTransferDTO{
		ID:           uuidString(s.ID),
		TripID:       uuidString(s.TripID),
		FromMemberID: uuidString(s.FromMemberID),
		ToMemberID:   uuidString(s.ToMemberID),
		AmountMinor:  s.AmountMinor,
		Status:       TransferStatus(s.Status),
		UpdatedAt:    s.UpdatedAt.Time,
	}
}

func parseUUID(s string) (pgtype.UUID, error) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(s), "-", "")
	if len(cleaned) != 32 {
		return pgtype.UUID{}, fmt.Errorf("invalid UUID")
	}
	var bytes [16]byte
	if _, err := hex.Decode(bytes[:], []byte(cleaned)); err != nil {
		return pgtype.UUID{}, fmt.Errorf("invalid UUID")
	}
	return pgtype.UUID{Bytes: bytes, Valid: true}, nil
}

func uuidString(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	b := u.Bytes
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
