package cosmosdb

import (
	"context"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of an account in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	accounts := m.accountsIn(in)
	if len(accounts) == 0 {
		return "", nil
	}

	return idgen.AzureID(in.Subscription, in.ResourceGroup, "Microsoft.DocumentDB", "databaseAccounts", accounts[0]), nil
}

// Purge deletes every account in the resource group in with its databases and
// containers.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	for _, account := range m.accountsIn(in) {
		m.meta.PurgeAccount(account)
		m.PurgeAccount(account)
	}

	return nil
}

func (m *Mock) accountsIn(in scope.Scope) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []string

	for name := range m.accountAttrs {
		a := m.accountAttrs[name]
		at := scope.Scope{Subscription: a.Subscription, ResourceGroup: a.ResourceGroup}

		if at.InResourceGroup(in.Subscription, in.ResourceGroup) {
			out = append(out, name)
		}
	}

	slices.Sort(out)

	return out
}
