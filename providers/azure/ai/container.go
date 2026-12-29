package ai

import (
	"cmp"
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/azureai/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of an AI services account, a machine learning workspace or registry in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return cmp.Or(
		containers.Held(m.accounts, in, "Microsoft.CognitiveServices", "accounts", func(v *driver.Account) (scope.Scope, string) {
			return scope.Scope{ResourceGroup: v.ResourceGroup}, v.Name
		}),
		containers.Held(m.mlWorkspaces, in, "Microsoft.MachineLearningServices", "workspaces", func(v *driver.MLWorkspace) (scope.Scope, string) {
			return scope.Scope{ResourceGroup: v.ResourceGroup}, v.Name
		}),
		containers.Held(m.registries, in, "Microsoft.MachineLearningServices", "registries", func(v *driver.Registry) (scope.Scope, string) {
			// A registry keeps its group only in its id.
			if !scope.IDInResourceGroup(v.ID, m.opts.AccountID, in.ResourceGroup) {
				return scope.Scope{}, ""
			}

			return in, v.Name
		}),
	), nil
}

// Purge deletes every Cognitive Services account and Machine
// Learning workspace or registry in resourceGroup, with all their children. It
// backs the ARM resource-group delete cascade. The stores key on resource
// group and name without the subscription, so one record answers for that
// group in every subscription; the purge follows the same rule and matches on
// the group alone.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	if in.ResourceGroup == "" {
		return nil
	}

	m.purgeAccountsInGroup(in.ResourceGroup)

	purgeGroupKeys(m.accountKeys, in.ResourceGroup)
	purgeGroupKeys(m.deployments, in.ResourceGroup)
	purgeGroupKeys(m.projects, in.ResourceGroup)
	purgeGroupKeys(m.raiPolicies, in.ResourceGroup)
	purgeGroupKeys(m.raiBlocklists, in.ResourceGroup)
	purgeGroupKeys(m.raiBlocklistItems, in.ResourceGroup)
	purgeGroupKeys(m.commitmentPlans, in.ResourceGroup)
	purgeGroupKeys(m.privateEndpoints, in.ResourceGroup)
	purgeGroupKeys(m.mlWorkspaces, in.ResourceGroup)
	purgeGroupKeys(m.computes, in.ResourceGroup)
	purgeGroupKeys(m.mlEndpoints, in.ResourceGroup)
	purgeGroupKeys(m.mlDeploys, in.ResourceGroup)
	purgeGroupKeys(m.jobs, in.ResourceGroup)
	purgeGroupKeys(m.assets, in.ResourceGroup)
	purgeGroupKeys(m.datastores, in.ResourceGroup)
	purgeGroupKeys(m.connections, in.ResourceGroup)
	purgeGroupKeys(m.mlSchedules, in.ResourceGroup)
	purgeGroupKeys(m.registries, in.ResourceGroup)

	return nil
}

func (m *Mock) purgeAccountsInGroup(resourceGroup string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	purgeGroupKeys(m.accounts, resourceGroup)

	for _, k := range m.deletedAccounts.Keys() {
		if d, ok := m.deletedAccounts.Get(k); ok && strings.EqualFold(d.Account.ResourceGroup, resourceGroup) {
			m.deletedAccounts.Delete(k)
		}
	}
}

// purgeGroupKeys deletes every entry whose "{rg}/..." key starts with the
// resource group, compared case-insensitively.
func purgeGroupKeys[V any](store *memstore.Store[V], resourceGroup string) {
	for _, k := range store.Keys() {
		if rg, _, ok := strings.Cut(k, "/"); ok && strings.EqualFold(rg, resourceGroup) {
			store.Delete(k)
		}
	}
}
