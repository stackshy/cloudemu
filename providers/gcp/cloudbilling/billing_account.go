package cloudbilling

import (
	"context"
	"fmt"
	"maps"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudbilling/driver"
)

// accountSeqStart offsets generated account ids past the seeded account so a
// created account never collides with the seed.
const accountSeqStart = 100

func accountNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "billing account not found: %s", id)
}

// CreateBillingAccount creates an open billing account with a generated id
// from the display name, master account and currency of in.
func (m *Mock) CreateBillingAccount(_ context.Context, in *driver.BillingAccount) (*driver.BillingAccount, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.accountSeq++
	n := accountSeqStart + m.accountSeq
	id := fmt.Sprintf("%06X-%06X-%06X", n, n, n)
	acct := &driver.BillingAccount{
		Name:                 driver.AccountsPrefix + id,
		Open:                 true,
		DisplayName:          in.DisplayName,
		MasterBillingAccount: in.MasterBillingAccount,
		CurrencyCode:         in.CurrencyCode,
	}
	m.accounts[id] = acct

	cp := *acct

	return &cp, nil
}

// GetBillingAccount returns a copy of the billing account id.
func (m *Mock) GetBillingAccount(_ context.Context, id string) (*driver.BillingAccount, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	a, ok := m.accounts[id]
	if !ok {
		return nil, accountNotFound(id)
	}

	cp := *a

	return &cp, nil
}

// ListBillingAccounts returns every billing account, sorted by name.
func (m *Mock) ListBillingAccounts(_ context.Context) ([]driver.BillingAccount, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]driver.BillingAccount, 0, len(m.accounts))
	for _, id := range slices.Sorted(maps.Keys(m.accounts)) {
		out = append(out, *m.accounts[id])
	}

	return out, nil
}

// PatchBillingAccount sets the display name of account id when displayName is
// set.
func (m *Mock) PatchBillingAccount(_ context.Context, id, displayName string) (*driver.BillingAccount, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	a, ok := m.accounts[id]
	if !ok {
		return nil, accountNotFound(id)
	}

	next := *a
	if displayName != "" {
		next.DisplayName = displayName
	}

	m.accounts[id] = &next
	cp := next

	return &cp, nil
}
