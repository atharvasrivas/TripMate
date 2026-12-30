package splits

import (
	"errors"
	"time"
)

var (
	ErrNotFound     = errors.New("resource not found")
	ErrInvalidInput = errors.New("invalid input")
	ErrConflict     = errors.New("conflict")
	ErrForbidden    = errors.New("forbidden")
)

type ExpenseType string

const (
	ExpenseSpend           ExpenseType = "spend"
	ExpenseRefund          ExpenseType = "refund"
	ExpenseCancellationFee ExpenseType = "cancellation_fee"
)

type SplitType string

const (
	SplitEqual      SplitType = "equal"
	SplitExact      SplitType = "exact"
	SplitPercentage SplitType = "percentage"
)

type TransferStatus string

const (
	TransferUnpaid              TransferStatus = "unpaid"
	TransferPendingConfirmation TransferStatus = "pending_confirmation"
	TransferPaid                TransferStatus = "paid"
)

type SplitInput struct {
	MemberID   string   `json:"memberId"`
	ShareMinor int64    `json:"shareMinor,omitempty"`
	Percentage *float64 `json:"percentage,omitempty"`
}

type ExpenseSplitDTO struct {
	MemberID   string   `json:"memberId"`
	ShareMinor int64    `json:"shareMinor"`
	Percentage *float64 `json:"percentage,omitempty"`
}

type ExpenseDTO struct {
	ID             string            `json:"id"`
	TripID         string            `json:"tripId"`
	StopID         *string           `json:"stopId,omitempty"`
	PaidByMemberID string            `json:"paidByMemberId"`
	Title          string            `json:"title"`
	Type           ExpenseType       `json:"type"`
	AmountMinor    int64             `json:"amountMinor"`
	Currency       string            `json:"currency"`
	SplitType      SplitType         `json:"splitType"`
	Splits         []ExpenseSplitDTO `json:"splits"`
	CreatedAt      time.Time         `json:"createdAt"`
}

type BudgetSummary struct {
	Currency                string `json:"currency"`
	TotalBudgetMinor        int64  `json:"totalBudgetMinor"`
	SpendTotalMinor         int64  `json:"spendTotalMinor"`
	CancellationFeeMinor    int64  `json:"cancellationFeeMinor"`
	RefundTotalMinor        int64  `json:"refundTotalMinor"`
	ActualSpentMinor        int64  `json:"actualSpentMinor"`
	ProjectedRemainingMinor int64  `json:"projectedRemainingMinor"`
}

type MemberBalance struct {
	MemberID        string `json:"memberId"`
	DisplayName     string `json:"displayName"`
	UpiID           string `json:"upiId,omitempty"`
	NetBalanceMinor int64  `json:"netBalanceMinor"`
}

type SettlementTransferDTO struct {
	ID           string         `json:"id"`
	TripID       string         `json:"tripId"`
	FromMemberID string         `json:"fromMemberId"`
	ToMemberID   string         `json:"toMemberId"`
	AmountMinor  int64          `json:"amountMinor"`
	Status       TransferStatus `json:"status"`
	UpdatedAt    time.Time      `json:"updatedAt"`
}

type LedgerResponse struct {
	Budget      BudgetSummary           `json:"budget"`
	Balances    []MemberBalance         `json:"balances"`
	Expenses    []ExpenseDTO            `json:"expenses"`
	Settlements []SettlementTransferDTO `json:"settlements"`
}

type CreateExpenseRequest struct {
	StopID         *string      `json:"stopId,omitempty"`
	PaidByMemberID string       `json:"paidByMemberId"`
	Title          string       `json:"title"`
	Type           ExpenseType  `json:"type"`
	AmountMinor    int64        `json:"amountMinor"`
	Currency       string       `json:"currency,omitempty"`
	SplitType      SplitType    `json:"splitType"`
	Splits         []SplitInput `json:"splits,omitempty"`
}

type CancelStopRequest struct {
	Refunded             bool         `json:"refunded"`
	RefundAmountMinor    *int64       `json:"refundAmountMinor,omitempty"`
	CancellationFeeMinor *int64       `json:"cancellationFeeMinor,omitempty"`
	PaidByMemberID       string       `json:"paidByMemberId,omitempty"`
	SplitType            SplitType    `json:"splitType,omitempty"`
	Splits               []SplitInput `json:"splits,omitempty"`
	Reason               string       `json:"reason,omitempty"`
}

type CancelledStopDTO struct {
	ID                  string  `json:"id"`
	TripID              string  `json:"tripId"`
	Name                string  `json:"name"`
	Status              string  `json:"status"`
	RefundedAmountMinor *int64  `json:"refundedAmountMinor,omitempty"`
	DisruptionReason    *string `json:"disruptionReason,omitempty"`
}

type CancelStopResponse struct {
	Stop        CancelledStopDTO        `json:"stop"`
	Expenses    []ExpenseDTO            `json:"expenses"`
	Budget      BudgetSummary           `json:"budget"`
	Settlements []SettlementTransferDTO `json:"settlements"`
}

type UpdateSettlementStatusRequest struct {
	Status TransferStatus `json:"status"`
}
