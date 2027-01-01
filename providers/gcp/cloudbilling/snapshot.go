package cloudbilling

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/cloudbilling/driver"
)

// billingSnapshot is the saved state. The catalog is static and not saved;
// the seeded account is, like any other, so a deleted or renamed seed stays
// that way.
type billingSnapshot struct {
	Accounts    map[string]*driver.BillingAccount     `json:"accounts,omitempty"`
	ProjectInfo map[string]*driver.ProjectBillingInfo `json:"projectInfo,omitempty"`
	Budgets     map[string]*driver.Budget             `json:"budgets,omitempty"`
	AccountSeq  uint64                                `json:"accountSeq,omitempty"`
}

// Snapshot captures accounts, project links, budgets and the id counter.
// IncludeBodies is unused.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	snap := billingSnapshot{
		Accounts:    make(map[string]*driver.BillingAccount, len(m.accounts)),
		ProjectInfo: make(map[string]*driver.ProjectBillingInfo, len(m.projectInfo)),
		Budgets:     make(map[string]*driver.Budget, len(m.budgets)),
		AccountSeq:  m.accountSeq,
	}

	for id, a := range m.accounts {
		cp := *a
		snap.Accounts[id] = &cp
	}

	for p, pi := range m.projectInfo {
		cp := *pi
		snap.ProjectInfo[p] = &cp
	}

	for k, b := range m.budgets {
		snap.Budgets[k] = b.Clone()
	}

	return snapshot.Encoded(snap)
}

// Restore replaces the state with the snapshot's.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap billingSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("cloudbilling: parse snapshot: %w", err)
	}

	accounts := make(map[string]*driver.BillingAccount, len(snap.Accounts))

	for id, a := range snap.Accounts {
		if a != nil {
			cp := *a
			accounts[id] = &cp
		}
	}

	info := make(map[string]*driver.ProjectBillingInfo, len(snap.ProjectInfo))

	for p, pi := range snap.ProjectInfo {
		if pi != nil {
			cp := *pi
			info[p] = &cp
		}
	}

	budgets := make(map[string]*driver.Budget, len(snap.Budgets))

	for k, b := range snap.Budgets {
		if b != nil {
			budgets[k] = b.Clone()
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.accounts = accounts
	m.projectInfo = info
	m.budgets = budgets
	m.accountSeq = snap.AccountSeq

	return nil
}
