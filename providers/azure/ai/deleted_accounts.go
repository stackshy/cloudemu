package ai

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/azureai/driver"
	subsdriver "github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

// accountSoftDeleteRetention is how long Azure keeps a soft-deleted Cognitive
// Services account before automatic purge.
const accountSoftDeleteRetention = 48 * time.Hour

func deletedAccountKey(location, resourceGroup, name string) string {
	return subsdriver.NormalizeLocation(location) + "/" +
		strings.ToLower(resourceGroup) + "/" + strings.ToLower(name)
}

func cloneDeletedAccount(d *driver.DeletedAccount) *driver.DeletedAccount {
	return &driver.DeletedAccount{
		Account:            *cloneAccount(&d.Account),
		DeletionDate:       d.DeletionDate,
		ScheduledPurgeDate: d.ScheduledPurgeDate,
	}
}

// softDeleteAccountLocked moves the live account at k into deletedAccounts.
// Caller must hold m.mu.
func (m *Mock) softDeleteAccountLocked(k string, a *driver.Account) {
	now := m.opts.Clock.Now().UTC()

	m.deletedAccounts.Set(deletedAccountKey(a.Location, a.ResourceGroup, a.Name), &driver.DeletedAccount{
		Account:            *cloneAccount(a),
		DeletionDate:       now.Format(time.RFC3339),
		ScheduledPurgeDate: now.Add(accountSoftDeleteRetention).Format(time.RFC3339),
	})
	m.accounts.Delete(k)
}

// pruneExpiredDeletedAccountsLocked drops soft-deleted accounts past their
// scheduled purge time. Caller must hold m.mu.
func (m *Mock) pruneExpiredDeletedAccountsLocked() {
	now := m.opts.Clock.Now().UTC()

	for k, d := range m.deletedAccounts.All() {
		purgeAt, err := time.Parse(time.RFC3339, d.ScheduledPurgeDate)
		if err != nil {
			continue
		}

		if !now.Before(purgeAt) {
			m.deletedAccounts.Delete(k)
			m.purgeAccountChildren(d.Account.ResourceGroup, d.Account.Name)
		}
	}
}

// hasDeletedAccountLocked reports whether a soft-deleted account exists for
// (resourceGroup, name). Caller must hold m.mu.
func (m *Mock) hasDeletedAccountLocked(resourceGroup, name string) bool {
	for _, d := range m.deletedAccounts.All() {
		if strings.EqualFold(d.Account.ResourceGroup, resourceGroup) &&
			strings.EqualFold(d.Account.Name, name) {
			return true
		}
	}

	return false
}

func (m *Mock) findLiveAccountLocked(resourceGroup, name string) *driver.Account {
	for _, a := range m.accounts.All() {
		if strings.EqualFold(a.ResourceGroup, resourceGroup) && strings.EqualFold(a.Name, name) {
			return a
		}
	}

	return nil
}

func (m *Mock) hasAnyAccountWithNameLocked(name string) bool {
	for _, a := range m.accounts.All() {
		if strings.EqualFold(a.Name, name) {
			return true
		}
	}

	for _, d := range m.deletedAccounts.All() {
		if strings.EqualFold(d.Account.Name, name) {
			return true
		}
	}

	return false
}

func (m *Mock) restoreAccount(location, resourceGroup, name string) (*driver.Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.pruneExpiredDeletedAccountsLocked()

	dk := deletedAccountKey(location, resourceGroup, name)

	d, ok := m.deletedAccounts.Get(dk)
	if !ok {
		if live := m.findLiveAccountLocked(resourceGroup, name); live != nil &&
			subsdriver.NormalizeLocation(live.Location) == subsdriver.NormalizeLocation(location) {
			return cloneAccount(live), nil
		}

		return nil, errors.Newf(errors.NotFound,
			"no soft-deleted account %q in location %q and resource group %q", name, location, resourceGroup)
	}

	acct := cloneAccount(&d.Account)
	acct.ProvisioningState = driver.StateSucceeded
	m.accounts.Set(key(acct.ResourceGroup, acct.Name), acct)
	m.deletedAccounts.Delete(dk)

	return cloneAccount(acct), nil
}

// GetDeletedAccount returns a soft-deleted Cognitive Services account.
func (m *Mock) GetDeletedAccount(_ context.Context, location, resourceGroup, name string) (*driver.DeletedAccount, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.pruneExpiredDeletedAccountsLocked()

	d, ok := m.deletedAccounts.Get(deletedAccountKey(location, resourceGroup, name))
	if !ok {
		return nil, errors.Newf(errors.NotFound,
			"deleted account %q not found in location %q and resource group %q", name, location, resourceGroup)
	}

	return cloneDeletedAccount(d), nil
}

// ListDeletedAccounts lists all soft-deleted Cognitive Services accounts.
func (m *Mock) ListDeletedAccounts(_ context.Context) ([]driver.DeletedAccount, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.pruneExpiredDeletedAccountsLocked()

	all := m.deletedAccounts.All()
	out := make([]driver.DeletedAccount, 0, len(all))

	for _, d := range all {
		out = append(out, *cloneDeletedAccount(d))
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Account.ResourceGroup != out[j].Account.ResourceGroup {
			return out[i].Account.ResourceGroup < out[j].Account.ResourceGroup
		}

		return out[i].Account.Name < out[j].Account.Name
	})

	return out, nil
}

// PurgeDeletedAccount permanently removes a soft-deleted account and its
// orphaned child resources, freeing its name for recreation.
func (m *Mock) PurgeDeletedAccount(_ context.Context, location, resourceGroup, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.pruneExpiredDeletedAccountsLocked()

	dk := deletedAccountKey(location, resourceGroup, name)

	d, ok := m.deletedAccounts.Get(dk)
	if !ok {
		return errors.Newf(errors.NotFound,
			"deleted account %q not found in location %q and resource group %q", name, location, resourceGroup)
	}

	m.deletedAccounts.Delete(dk)
	m.purgeAccountChildren(d.Account.ResourceGroup, d.Account.Name)

	return nil
}

func (m *Mock) purgeAccountChildren(resourceGroup, name string) {
	m.accountKeys.Delete(key(resourceGroup, name))

	prefix := key(resourceGroup, name) + "/"
	purgePrefix(m.deployments, prefix)
	purgePrefix(m.projects, prefix)
	purgePrefix(m.raiPolicies, prefix)
	purgePrefix(m.raiBlocklists, prefix)
	purgePrefix(m.raiBlocklistItems, prefix)
	purgePrefix(m.commitmentPlans, prefix)
	purgePrefix(m.privateEndpoints, prefix)
	purgePrefix(m.accountConnections, prefix)
	purgePrefix(m.projectConnections, prefix)

	if !m.hasAnyAccountWithNameLocked(name) {
		m.purgeAccountDataPlaneLocked(name)
	}
}

func (m *Mock) purgeAccountDataPlaneLocked(account string) {
	purgeLeadingSegment(m.assistants, account)
	purgeLeadingSegment(m.threads, account)
	purgeLeadingSegment(m.messages, account)
	purgeLeadingSegment(m.runs, account)
}

func purgeLeadingSegment[V any](store *memstore.Store[V], segment string) {
	for _, k := range store.Keys() {
		if first, _, ok := strings.Cut(k, "/"); ok && strings.EqualFold(first, segment) {
			store.Delete(k)
		}
	}
}

func purgePrefix[V any](store *memstore.Store[V], prefix string) {
	for _, k := range store.Keys() {
		if strings.HasPrefix(k, prefix) {
			store.Delete(k)
		}
	}
}
