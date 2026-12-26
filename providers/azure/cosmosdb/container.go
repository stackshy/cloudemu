package cosmosdb

import (
	"cmp"
	"context"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/containers"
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
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	for _, account := range m.accountsIn(in) {
		m.meta.PurgeAccount(account)
		m.PurgeAccount(ctx, account)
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

// accountID is the ARM id of the account name, or "".
func (m *Mock) accountID(ctx context.Context, name string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	a, ok := m.accountAttrs[name]
	if !ok || a.ResourceGroup == "" {
		return ""
	}

	return idgen.AzureID(cmp.Or(a.Subscription, scope.SubscriptionOr(ctx, m.opts.AccountID)), a.ResourceGroup,
		"Microsoft.DocumentDB", "databaseAccounts", name)
}

// databaseTypes lists the ARM types a database of an account can have. The store
// does not know which one a database was created as.
func databaseTypes() []string {
	return []string{"sqlDatabases", "mongodbDatabases", "gremlinDatabases", "cassandraKeyspaces", "tables"}
}

func (m *Mock) childDeleted(account, kind, name string) {
	ctx := context.Background()

	m.Extensions().DeletedID(ctx, nil, containers.ChildID(m.accountID(ctx, account), kind, name))
}

// reportDeleted reports the child name of account, under each type it can have.
func (s *Meta) reportDeleted(account, name string, kinds ...string) {
	if s.childDeleted == nil || account == "" || name == "" {
		return
	}

	for _, kind := range kinds {
		s.childDeleted(account, kind, name)
	}
}
