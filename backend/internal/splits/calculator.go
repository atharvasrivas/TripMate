package splits

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

const pctScale = 10000 // 100.0000% = 1,000,000 scaled units

// CalculateSplits computes integer-paise splits for Equal, Exact, or Percentage modes.
// It guarantees sum(shareMinor) == amountMinor for every valid input.
func CalculateSplits(amountMinor int64, splitType SplitType, inputs []SplitInput, tripMemberIDs []string) ([]ExpenseSplitDTO, error) {
	if amountMinor <= 0 {
		return nil, fmt.Errorf("%w: amountMinor must be positive", ErrInvalidInput)
	}
	if len(tripMemberIDs) == 0 {
		return nil, fmt.Errorf("%w: trip has no members", ErrInvalidInput)
	}

	validMembers := make(map[string]struct{}, len(tripMemberIDs))
	for _, id := range tripMemberIDs {
		validMembers[id] = struct{}{}
	}

	switch splitType {
	case SplitEqual:
		targets := make([]string, 0, len(tripMemberIDs))
		if len(inputs) == 0 {
			targets = append(targets, tripMemberIDs...)
		} else {
			seen := make(map[string]struct{}, len(inputs))
			for _, in := range inputs {
				id := strings.TrimSpace(in.MemberID)
				if _, ok := validMembers[id]; !ok {
					return nil, fmt.Errorf("%w: member %q does not belong to trip", ErrInvalidInput, in.MemberID)
				}
				if _, dup := seen[id]; dup {
					return nil, fmt.Errorf("%w: duplicate member %q in splits", ErrInvalidInput, id)
				}
				seen[id] = struct{}{}
				targets = append(targets, id)
			}
		}
		return splitEqually(amountMinor, targets), nil

	case SplitExact:
		if len(inputs) == 0 {
			return nil, fmt.Errorf("%w: exact split requires splits", ErrInvalidInput)
		}
		seen := make(map[string]struct{}, len(inputs))
		out := make([]ExpenseSplitDTO, 0, len(inputs))
		var sum int64
		for _, in := range inputs {
			id := strings.TrimSpace(in.MemberID)
			if _, ok := validMembers[id]; !ok {
				return nil, fmt.Errorf("%w: member %q does not belong to trip", ErrInvalidInput, in.MemberID)
			}
			if _, dup := seen[id]; dup {
				return nil, fmt.Errorf("%w: duplicate member %q in splits", ErrInvalidInput, id)
			}
			if in.ShareMinor < 0 {
				return nil, fmt.Errorf("%w: shareMinor cannot be negative", ErrInvalidInput)
			}
			seen[id] = struct{}{}
			sum += in.ShareMinor
			out = append(out, ExpenseSplitDTO{
				MemberID:   id,
				ShareMinor: in.ShareMinor,
			})
		}
		if sum != amountMinor {
			return nil, fmt.Errorf("%w: sum of shareMinor (%d) must equal amountMinor (%d)", ErrInvalidInput, sum, amountMinor)
		}
		return out, nil

	case SplitPercentage:
		if len(inputs) == 0 {
			return nil, fmt.Errorf("%w: percentage split requires splits", ErrInvalidInput)
		}
		type pctEntry struct {
			memberID  string
			pct       float64
			scaledPct int64
			floor     int64
			remainder int64
			origIdx   int
		}
		seen := make(map[string]struct{}, len(inputs))
		entries := make([]pctEntry, 0, len(inputs))
		var totalScaled int64
		for idx, in := range inputs {
			id := strings.TrimSpace(in.MemberID)
			if _, ok := validMembers[id]; !ok {
				return nil, fmt.Errorf("%w: member %q does not belong to trip", ErrInvalidInput, in.MemberID)
			}
			if _, dup := seen[id]; dup {
				return nil, fmt.Errorf("%w: duplicate member %q in splits", ErrInvalidInput, id)
			}
			if in.Percentage == nil {
				return nil, fmt.Errorf("%w: percentage is required for member %q", ErrInvalidInput, id)
			}
			pct := *in.Percentage
			if math.IsNaN(pct) || math.IsInf(pct, 0) || pct < 0 || pct > 100 {
				return nil, fmt.Errorf("%w: percentage for member %q must be between 0 and 100", ErrInvalidInput, id)
			}
			scaled := int64(math.Round(pct * pctScale))
			totalScaled += scaled
			seen[id] = struct{}{}
			entries = append(entries, pctEntry{
				memberID:  id,
				pct:       pct,
				scaledPct: scaled,
				origIdx:   idx,
			})
		}
		if totalScaled != 100*pctScale {
			return nil, fmt.Errorf("%w: percentages must sum to 100", ErrInvalidInput)
		}

		var allocated int64
		for i := range entries {
			num := amountMinor * entries[i].scaledPct
			entries[i].floor = num / totalScaled
			entries[i].remainder = num % totalScaled
			allocated += entries[i].floor
		}

		leftover := amountMinor - allocated
		order := make([]int, len(entries))
		for i := range entries {
			order[i] = i
		}
		sort.SliceStable(order, func(a, b int) bool {
			ia, ib := order[a], order[b]
			if entries[ia].remainder != entries[ib].remainder {
				return entries[ia].remainder > entries[ib].remainder
			}
			return entries[ia].origIdx < entries[ib].origIdx
		})
		for k := int64(0); k < leftover; k++ {
			entries[order[k]].floor++
		}

		out := make([]ExpenseSplitDTO, len(entries))
		for i, e := range entries {
			pctCopy := e.pct
			out[i] = ExpenseSplitDTO{
				MemberID:   e.memberID,
				ShareMinor: e.floor,
				Percentage: &pctCopy,
			}
		}
		return out, nil

	default:
		return nil, fmt.Errorf("%w: unsupported splitType %q", ErrInvalidInput, splitType)
	}
}

func splitEqually(amountMinor int64, memberIDs []string) []ExpenseSplitDTO {
	n := int64(len(memberIDs))
	base := amountMinor / n
	rem := amountMinor % n
	out := make([]ExpenseSplitDTO, len(memberIDs))
	for i, id := range memberIDs {
		share := base
		if int64(i) < rem {
			share++
		}
		out[i] = ExpenseSplitDTO{
			MemberID:   id,
			ShareMinor: share,
		}
	}
	return out
}

// ComputeBudgetSummary calculates Total, Actual Spent, Refunded, and Projected Remaining in integer paise.
func ComputeBudgetSummary(currency string, totalBudgetMinor int64, expenses []ExpenseDTO) BudgetSummary {
	summary := BudgetSummary{
		Currency:         currency,
		TotalBudgetMinor: totalBudgetMinor,
	}
	for _, exp := range expenses {
		switch exp.Type {
		case ExpenseSpend:
			summary.SpendTotalMinor += exp.AmountMinor
		case ExpenseCancellationFee:
			summary.CancellationFeeMinor += exp.AmountMinor
		case ExpenseRefund:
			summary.RefundTotalMinor += exp.AmountMinor
		}
	}
	summary.ActualSpentMinor = summary.SpendTotalMinor + summary.CancellationFeeMinor - summary.RefundTotalMinor
	summary.ProjectedRemainingMinor = summary.TotalBudgetMinor - summary.ActualSpentMinor
	return summary
}

// ComputeMemberBalances computes signed net balances in integer paise for each member.
// Positive balance means the member is owed money; negative means the member owes money.
func ComputeMemberBalances(memberIDs []string, expenses []ExpenseDTO) map[string]int64 {
	balances := make(map[string]int64, len(memberIDs))
	for _, id := range memberIDs {
		balances[id] = 0
	}

	for _, exp := range expenses {
		switch exp.Type {
		case ExpenseSpend, ExpenseCancellationFee:
			balances[exp.PaidByMemberID] += exp.AmountMinor
			for _, sp := range exp.Splits {
				balances[sp.MemberID] -= sp.ShareMinor
			}
		case ExpenseRefund:
			// PaidByMemberID is the refund recipient holding returned group cash.
			balances[exp.PaidByMemberID] -= exp.AmountMinor
			for _, sp := range exp.Splits {
				balances[sp.MemberID] += sp.ShareMinor
			}
		}
	}
	return balances
}
