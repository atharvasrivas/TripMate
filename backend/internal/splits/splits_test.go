package splits

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/atharvasrivas/tripmate/backend/internal/auth"
	"github.com/atharvasrivas/tripmate/backend/internal/realtime"
	"github.com/go-chi/chi/v5"
)

func ptrFloat(v float64) *float64 { return &v }

func TestCalculateSplitsEqualRounding(t *testing.T) {
	members := []string{"rahul", "tina", "anjali"}

	// ₹650.00 = 65000 paise -> 21667 + 21667 + 21666 = 65000
	got, err := CalculateSplits(65000, SplitEqual, nil, members)
	if err != nil {
		t.Fatalf("CalculateSplits equal failed: %v", err)
	}
	want := []int64{21667, 21667, 21666}
	var sum int64
	for i, sp := range got {
		if sp.ShareMinor != want[i] {
			t.Errorf("member %s share = %d, want %d", sp.MemberID, sp.ShareMinor, want[i])
		}
		sum += sp.ShareMinor
	}
	if sum != 65000 {
		t.Fatalf("sum = %d, want 65000", sum)
	}

	// 1 paisa among 3 members -> 1, 0, 0
	one, err := CalculateSplits(1, SplitEqual, nil, members)
	if err != nil {
		t.Fatalf("CalculateSplits 1 paisa failed: %v", err)
	}
	if one[0].ShareMinor != 1 || one[1].ShareMinor != 0 || one[2].ShareMinor != 0 {
		t.Fatalf("unexpected 1-paisa split: %+v", one)
	}
}

func TestCalculateSplitsExactValidation(t *testing.T) {
	members := []string{"rahul", "tina", "anjali"}

	valid := []SplitInput{
		{MemberID: "rahul", ShareMinor: 30000},
		{MemberID: "tina", ShareMinor: 20000},
		{MemberID: "anjali", ShareMinor: 15000},
	}
	got, err := CalculateSplits(65000, SplitExact, valid, members)
	if err != nil || len(got) != 3 {
		t.Fatalf("expected valid exact split, got %v err=%v", got, err)
	}

	// Sum mismatch must be rejected.
	mismatch := []SplitInput{
		{MemberID: "rahul", ShareMinor: 30000},
		{MemberID: "tina", ShareMinor: 20000},
		{MemberID: "anjali", ShareMinor: 14999},
	}
	if _, err := CalculateSplits(65000, SplitExact, mismatch, members); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for exact sum mismatch, got %v", err)
	}

	// Negative share must be rejected.
	neg := []SplitInput{
		{MemberID: "rahul", ShareMinor: 65001},
		{MemberID: "tina", ShareMinor: -1},
	}
	if _, err := CalculateSplits(65000, SplitExact, neg, members); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for negative share, got %v", err)
	}
}

func TestCalculateSplitsPercentageZeroFloatDrift(t *testing.T) {
	members := []string{"rahul", "tina", "anjali"}

	inputs := []SplitInput{
		{MemberID: "rahul", Percentage: ptrFloat(50)},
		{MemberID: "tina", Percentage: ptrFloat(25)},
		{MemberID: "anjali", Percentage: ptrFloat(25)},
	}
	// 101 paise: 50% = 50.5, 25% = 25.25, 25% = 25.25 -> largest remainder goes to rahul (51, 25, 25)
	got, err := CalculateSplits(101, SplitPercentage, inputs, members)
	if err != nil {
		t.Fatalf("CalculateSplits percentage failed: %v", err)
	}
	var sum int64
	for _, sp := range got {
		sum += sp.ShareMinor
	}
	if sum != 101 {
		t.Fatalf("sum = %d, want 101", sum)
	}
	if got[0].ShareMinor != 51 || got[1].ShareMinor != 25 || got[2].ShareMinor != 25 {
		t.Fatalf("unexpected percentage shares: %+v", got)
	}

	// Percentages not summing to 100 must be rejected.
	bad := []SplitInput{
		{MemberID: "rahul", Percentage: ptrFloat(50)},
		{MemberID: "tina", Percentage: ptrFloat(40)},
	}
	if _, err := CalculateSplits(1000, SplitPercentage, bad, members); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad percentage sum, got %v", err)
	}
}

func TestRefundVsSunkCostLedgerAndBalances(t *testing.T) {
	members := []string{"rahul", "tina", "anjali"}
	totalBudget := int64(12000000) // ₹1,20,000

	// 1. Rahul pays ₹600 (60000 paise) for Tegalalang tour split equally (20000 each).
	spendSplits, _ := CalculateSplits(60000, SplitEqual, nil, members)
	spend := ExpenseDTO{
		ID:             "exp1",
		PaidByMemberID: "rahul",
		Type:           ExpenseSpend,
		AmountMinor:    60000,
		SplitType:      SplitEqual,
		Splits:         spendSplits,
	}

	// 2. Tour cancelled with partial refund of ₹450 (45000 paise) to Rahul,
	//    leaving ₹150 (15000 paise) as non-refundable sunk cost.
	refundSplits, _ := CalculateSplits(45000, SplitEqual, nil, members)
	refund := ExpenseDTO{
		ID:             "exp2",
		PaidByMemberID: "rahul",
		Type:           ExpenseRefund,
		AmountMinor:    45000,
		SplitType:      SplitEqual,
		Splits:         refundSplits,
	}

	// Budget: spend 60000 - refund 45000 = actualSpent 15000
	summary := ComputeBudgetSummary("INR", totalBudget, []ExpenseDTO{spend, refund})
	if summary.ActualSpentMinor != 15000 {
		t.Errorf("ActualSpentMinor = %d, want 15000", summary.ActualSpentMinor)
	}
	if summary.RefundTotalMinor != 45000 {
		t.Errorf("RefundTotalMinor = %d, want 45000", summary.RefundTotalMinor)
	}
	if summary.ProjectedRemainingMinor != totalBudget-15000 {
		t.Errorf("ProjectedRemainingMinor = %d, want %d", summary.ProjectedRemainingMinor, totalBudget-15000)
	}

	// Balances: net spend is 15000 (5000 each). Rahul net = +10000, Tina = -5000, Anjali = -5000.
	balances := ComputeMemberBalances(members, []ExpenseDTO{spend, refund})
	if balances["rahul"] != 10000 || balances["tina"] != -5000 || balances["anjali"] != -5000 {
		t.Fatalf("unexpected balances after partial refund: %+v", balances)
	}

	// 3. Also verify standalone sunk-cost cancellation_fee (e.g. ₹300 = 30000 paise paid by Tina).
	feeSplits, _ := CalculateSplits(30000, SplitEqual, nil, members)
	fee := ExpenseDTO{
		ID:             "exp3",
		PaidByMemberID: "tina",
		Type:           ExpenseCancellationFee,
		AmountMinor:    30000,
		SplitType:      SplitEqual,
		Splits:         feeSplits,
	}
	summaryWithFee := ComputeBudgetSummary("INR", totalBudget, []ExpenseDTO{spend, refund, fee})
	if summaryWithFee.CancellationFeeMinor != 30000 || summaryWithFee.ActualSpentMinor != 45000 {
		t.Fatalf("unexpected summary with cancellation fee: %+v", summaryWithFee)
	}
}

func TestComputeMinimumTransfersAndStatusTransitions(t *testing.T) {
	// 4 members:
	// A: +50000, B: +10000, C: -35000, D: -25000
	balances := map[string]int64{
		"a": 50000,
		"b": 10000,
		"c": -35000,
		"d": -25000,
	}

	transfers := ComputeMinimumTransfers(balances)
	if len(transfers) != 3 {
		t.Fatalf("expected 3 transfers, got %d: %+v", len(transfers), transfers)
	}

	// Apply transfers to verify every member reaches 0.
	settled := map[string]int64{
		"a": 50000,
		"b": 10000,
		"c": -35000,
		"d": -25000,
	}
	for _, tr := range transfers {
		if tr.AmountMinor <= 0 || tr.FromMemberID == tr.ToMemberID {
			t.Fatalf("invalid transfer: %+v", tr)
		}
		settled[tr.FromMemberID] += tr.AmountMinor
		settled[tr.ToMemberID] -= tr.AmountMinor
	}
	for m, bal := range settled {
		if bal != 0 {
			t.Fatalf("member %s non-zero after settlement: %d", m, bal)
		}
	}

	// 3-state status transitions
	if err := ValidateTransferStatusTransition(TransferUnpaid, TransferPendingConfirmation); err != nil {
		t.Errorf("unpaid -> pending_confirmation should succeed: %v", err)
	}
	if err := ValidateTransferStatusTransition(TransferPendingConfirmation, TransferPaid); err != nil {
		t.Errorf("pending_confirmation -> paid should succeed: %v", err)
	}
	if err := ValidateTransferStatusTransition(TransferPendingConfirmation, TransferUnpaid); err != nil {
		t.Errorf("pending_confirmation -> unpaid should succeed: %v", err)
	}
	if err := ValidateTransferStatusTransition(TransferUnpaid, TransferPaid); !errors.Is(err, ErrConflict) {
		t.Errorf("unpaid -> paid should fail with ErrConflict, got %v", err)
	}
	if err := ValidateTransferStatusTransition(TransferPaid, TransferUnpaid); !errors.Is(err, ErrConflict) {
		t.Errorf("paid -> unpaid should fail with ErrConflict, got %v", err)
	}
}

type stubMembers struct {
	role     auth.Role
	isMember bool
}

func (s stubMembers) GetTripMemberRole(_ context.Context, _, _ string) (auth.Role, bool, error) {
	return s.role, s.isMember, nil
}

type stubBroadcaster struct {
	events []realtime.Event
}

func (b *stubBroadcaster) Publish(_ string, ev realtime.Event) {
	b.events = append(b.events, ev)
}

type stubStore struct {
	ledger   LedgerResponse
	cancel   CancelStopResponse
	updated  SettlementTransferDTO
	err      error
	lastReq  CreateExpenseRequest
	lastStop CancelStopRequest
}

func (s *stubStore) GetLedger(_ context.Context, _ string) (LedgerResponse, error) {
	return s.ledger, s.err
}

func (s *stubStore) CreateExpense(_ context.Context, tripID string, req CreateExpenseRequest) (ExpenseDTO, error) {
	s.lastReq = req
	if s.err != nil {
		return ExpenseDTO{}, s.err
	}
	return ExpenseDTO{
		ID:             "33333333-3333-3333-3333-333333333333",
		TripID:         tripID,
		PaidByMemberID: req.PaidByMemberID,
		Title:          req.Title,
		Type:           req.Type,
		AmountMinor:    req.AmountMinor,
		Currency:       "INR",
		SplitType:      req.SplitType,
		CreatedAt:      time.Now().UTC(),
	}, nil
}

func (s *stubStore) DeleteExpense(_ context.Context, _, _ string) error {
	return s.err
}

func (s *stubStore) CancelStop(_ context.Context, _, _, _ string, req CancelStopRequest) (CancelStopResponse, error) {
	s.lastStop = req
	return s.cancel, s.err
}

func (s *stubStore) ListSettlements(_ context.Context, _ string) ([]SettlementTransferDTO, error) {
	return s.ledger.Settlements, s.err
}

func (s *stubStore) UpdateSettlementStatus(_ context.Context, _, _ string, status TransferStatus) (SettlementTransferDTO, error) {
	s.updated.Status = status
	return s.updated, s.err
}

func TestSplitsHandlersAndRBAC(t *testing.T) {
	tripID := "11111111-1111-1111-1111-111111111111"
	stopID := "22222222-2222-2222-2222-222222222222"
	transferID := "44444444-4444-4444-4444-444444444444"
	memberID := "55555555-5555-5555-5555-555555555555"

	store := &stubStore{
		cancel: CancelStopResponse{
			Stop: CancelledStopDTO{ID: stopID, TripID: tripID, Name: "Tegalalang", Status: "cancelled"},
		},
		updated: SettlementTransferDTO{ID: transferID, TripID: tripID, Status: TransferPendingConfirmation},
	}
	broadcaster := &stubBroadcaster{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	mount := func(role auth.Role, isMember bool) http.Handler {
		r := chi.NewRouter()
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				ctx := auth.WithIdentity(req.Context(), auth.Identity{UserID: "usr_1"})
				next.ServeHTTP(w, req.WithContext(ctx))
			})
		})
		h := NewHandler(store, stubMembers{role: role, isMember: isMember}, logger).WithBroadcaster(broadcaster)
		h.RegisterRoutes(r)
		return r
	}

	// Viewer cannot create expense -> 403
	viewerRouter := mount(auth.RoleViewer, true)
	req := httptest.NewRequest(http.MethodPost, "/trips/"+tripID+"/expenses", bytes.NewBufferString(`{"paidByMemberId":"`+memberID+`","title":"Coffee","type":"spend","amountMinor":65000,"splitType":"equal"}`))
	rec := httptest.NewRecorder()
	viewerRouter.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer, got %d", rec.Code)
	}

	// Editor creates expense -> 201 + SSE broadcasts
	editorRouter := mount(auth.RoleEditor, true)
	req = httptest.NewRequest(http.MethodPost, "/trips/"+tripID+"/expenses", bytes.NewBufferString(`{"paidByMemberId":"`+memberID+`","title":"Coffee","type":"spend","amountMinor":65000,"splitType":"equal"}`))
	rec = httptest.NewRecorder()
	editorRouter.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for editor createExpense, got %d: %s", rec.Code, rec.Body.String())
	}

	// Editor cancels stop with refund toggle -> 200
	req = httptest.NewRequest(http.MethodPost, "/trips/"+tripID+"/stops/"+stopID+"/cancel", bytes.NewBufferString(`{"refunded":true,"refundAmountMinor":45000,"reason":"Heavy rain"}`))
	rec = httptest.NewRecorder()
	editorRouter.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for cancelStop, got %d: %s", rec.Code, rec.Body.String())
	}
	if !store.lastStop.Refunded {
		t.Errorf("expected Refunded=true")
	}

	// Editor updates settlement status -> 200
	req = httptest.NewRequest(http.MethodPatch, "/trips/"+tripID+"/settlements/"+transferID, bytes.NewBufferString(`{"status":"pending_confirmation"}`))
	rec = httptest.NewRecorder()
	editorRouter.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for updateSettlementStatus, got %d: %s", rec.Code, rec.Body.String())
	}
	var gotTransfer SettlementTransferDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &gotTransfer); err != nil {
		t.Fatalf("unmarshal transfer: %v", err)
	}
	if gotTransfer.Status != TransferPendingConfirmation {
		t.Errorf("expected pending_confirmation, got %q", gotTransfer.Status)
	}
	if len(broadcaster.events) < 4 {
		t.Errorf("expected SSE broadcasts, got %d", len(broadcaster.events))
	}
}
