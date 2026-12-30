// Package cloudbilling is the in-memory backend for the Cloud Billing control
// plane and the Budget API: billing accounts, project billing links and
// budgets, plus a static service and SKU catalog. It owns every account,
// link, budget and the account id counter, so they are saved with the GCP
// provider. Spend figures are not modeled; real GCP exposes them through the
// BigQuery billing export, not this API.
package cloudbilling

import (
	"sync"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/cloudbilling/driver"
)

var (
	_ driver.CloudBilling    = (*Mock)(nil)
	_ snapshot.Snapshottable = (*Mock)(nil)
)

// Mock holds the billing accounts, project links and budgets.
type Mock struct {
	mu sync.RWMutex
	// accounts is keyed by billing-account id (the {id} in billingAccounts/{id}).
	accounts map[string]*driver.BillingAccount
	// projectInfo is keyed by project id; a project absent from the map has no
	// billing link yet.
	projectInfo map[string]*driver.ProjectBillingInfo
	// budgets is keyed by "{accountID}/{budgetID}".
	budgets map[string]*driver.Budget
	// accountSeq numbers generated billing-account ids.
	accountSeq uint64
}

// New returns a backend holding the one seeded, open billing account.
func New() *Mock {
	return &Mock{
		accounts:    map[string]*driver.BillingAccount{SeedAccountID: seedAccount()},
		projectInfo: map[string]*driver.ProjectBillingInfo{},
		budgets:     map[string]*driver.Budget{},
	}
}
