package cloudbilling

import (
	"context"
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/cloudbilling/driver"
)

func budgetNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "budget not found: %s", id)
}

func budgetKey(accountID, budgetID string) string {
	return accountID + "/" + budgetID
}

// CreateBudget stores in as a new budget of account id, with a generated id
// and etag.
func (m *Mock) CreateBudget(_ context.Context, accountID string, in *driver.Budget) (*driver.Budget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.accounts[accountID]; !ok {
		return nil, accountNotFound(accountID)
	}

	b := in.Clone()
	budgetID := idgen.UUID()
	b.Name = driver.AccountsPrefix + accountID + "/budgets/" + budgetID
	b.Etag = idgen.UUID()
	m.budgets[budgetKey(accountID, budgetID)] = b

	return b.Clone(), nil
}

// GetBudget returns a copy of one budget.
func (m *Mock) GetBudget(_ context.Context, accountID, budgetID string) (*driver.Budget, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	b, ok := m.budgets[budgetKey(accountID, budgetID)]
	if !ok {
		return nil, budgetNotFound(budgetID)
	}

	return b.Clone(), nil
}

// ListBudgets returns copies of the budgets of account id, sorted by name.
func (m *Mock) ListBudgets(_ context.Context, accountID string) ([]driver.Budget, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if _, ok := m.accounts[accountID]; !ok {
		return nil, accountNotFound(accountID)
	}

	prefix := accountID + "/"

	var all []driver.Budget

	for _, key := range slices.Sorted(maps.Keys(m.budgets)) {
		if strings.HasPrefix(key, prefix) {
			all = append(all, *m.budgets[key].Clone())
		}
	}

	return all, nil
}

// PatchBudget overlays the set fields of in onto the budget and gives it a new
// etag. The name and etag are server-owned and never taken from in.
func (m *Mock) PatchBudget(_ context.Context, accountID, budgetID string, in *driver.Budget) (*driver.Budget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := budgetKey(accountID, budgetID)

	b, ok := m.budgets[key]
	if !ok {
		return nil, budgetNotFound(budgetID)
	}

	next := b.Clone()
	applyBudgetPatch(next, in.Clone())
	next.Etag = idgen.UUID()
	m.budgets[key] = next

	return next.Clone(), nil
}

func applyBudgetPatch(b, in *driver.Budget) {
	if in.DisplayName != "" {
		b.DisplayName = in.DisplayName
	}

	if in.Amount != nil {
		b.Amount = in.Amount
	}

	if in.BudgetFilter != nil {
		b.BudgetFilter = in.BudgetFilter
	}

	if in.ThresholdRules != nil {
		b.ThresholdRules = in.ThresholdRules
	}

	if in.NotificationsRule != nil {
		b.NotificationsRule = in.NotificationsRule
	}

	if in.OwnershipScope != "" {
		b.OwnershipScope = in.OwnershipScope
	}
}

// DeleteBudget removes one budget.
func (m *Mock) DeleteBudget(_ context.Context, accountID, budgetID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := budgetKey(accountID, budgetID)
	if _, ok := m.budgets[key]; !ok {
		return budgetNotFound(budgetID)
	}

	delete(m.budgets, key)

	return nil
}
