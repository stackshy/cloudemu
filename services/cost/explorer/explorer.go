// Package explorer answers the AWS Cost Explorer operations from a resource
// inventory, priced with services/cost. It holds no state.
package explorer

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/services/cost"
)

// Reasons of the errors that are not a plain bad request.
const (
	ReasonDataUnavailable  = "DataUnavailableException"
	ReasonInvalidNextToken = "InvalidNextTokenException"
)

// Commitments returns the plans in force at any time in [start, end), such as
// ListReportCommitments of the Savings Plans driver.
type Commitments func(ctx context.Context, start, end time.Time) ([]cost.Commitment, error)

// Explorer reports the cost of an inventory.
type Explorer struct {
	inv       cost.Inventory
	plans     Commitments // nil: no Savings Plans reports
	accountID string
}

// New returns an Explorer of inv, such as the ResourceDiscovery engine of a
// provider. The Savings Plans operations report on plans, which belong to
// accountID (the LINKED_ACCOUNT dimension). plans may be nil.
func New(inv cost.Inventory, plans Commitments, accountID string) *Explorer {
	return &Explorer{inv: inv, plans: plans, accountID: accountID}
}
