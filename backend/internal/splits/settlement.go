package splits

import (
	"fmt"
	"sort"
)

// TransferSuggestion represents a simplified settlement payment from one member to another.
type TransferSuggestion struct {
	FromMemberID string
	ToMemberID   string
	AmountMinor  int64
}

type balanceNode struct {
	memberID string
	amount   int64
}

// ComputeMinimumTransfers uses a deterministic greedy matching algorithm to settle all net balances
// with minimal transfers.
func ComputeMinimumTransfers(netBalances map[string]int64) []TransferSuggestion {
	var creditors []balanceNode
	var debtors []balanceNode

	for memberID, bal := range netBalances {
		if bal > 0 {
			creditors = append(creditors, balanceNode{memberID: memberID, amount: bal})
		} else if bal < 0 {
			debtors = append(debtors, balanceNode{memberID: memberID, amount: -bal})
		}
	}

	if len(creditors) == 0 || len(debtors) == 0 {
		return nil
	}

	sortNodes := func(nodes []balanceNode) {
		sort.Slice(nodes, func(i, j int) bool {
			if nodes[i].amount != nodes[j].amount {
				return nodes[i].amount > nodes[j].amount
			}
			return nodes[i].memberID < nodes[j].memberID
		})
	}

	var transfers []TransferSuggestion
	for len(creditors) > 0 && len(debtors) > 0 {
		sortNodes(creditors)
		sortNodes(debtors)

		c := &creditors[0]
		d := &debtors[0]

		amt := c.amount
		if d.amount < amt {
			amt = d.amount
		}
		if amt > 0 {
			transfers = append(transfers, TransferSuggestion{
				FromMemberID: d.memberID,
				ToMemberID:   c.memberID,
				AmountMinor:  amt,
			})
		}

		c.amount -= amt
		d.amount -= amt
		if c.amount == 0 {
			creditors = creditors[1:]
		}
		if d.amount == 0 {
			debtors = debtors[1:]
		}
	}

	return transfers
}

// ValidateTransferStatusTransition enforces the 3-state settlement flow:
// unpaid -> pending_confirmation -> paid (with pending_confirmation -> unpaid allowed for rejection).
func ValidateTransferStatusTransition(current, next TransferStatus) error {
	if current == next {
		return nil
	}
	switch current {
	case TransferUnpaid:
		if next == TransferPendingConfirmation {
			return nil
		}
	case TransferPendingConfirmation:
		if next == TransferPaid || next == TransferUnpaid {
			return nil
		}
	case TransferPaid:
		// Terminal state.
	}
	return fmt.Errorf("%w: invalid settlement status transition from %q to %q", ErrConflict, current, next)
}
