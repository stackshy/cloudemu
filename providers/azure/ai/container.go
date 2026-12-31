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

	m.purgeCognitiveServicesInGroup(in.ResourceGroup)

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

// purgeCognitiveServicesInGroup deletes live Cognitive Services accounts and
// their children in resourceGroup while retaining soft-deleted accounts and
// their children so they can still be restored after the group is recreated.
func (m *Mock) purgeCognitiveServicesInGroup(resourceGroup string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.pruneExpiredDeletedAccountsLocked()

	preserved := make(map[string]struct{})

	for _, d := range m.deletedAccounts.All() {
		if strings.EqualFold(d.Account.ResourceGroup, resourceGroup) {
			preserved[strings.ToLower(d.Account.Name)] = struct{}{}
		}
	}

	var purgedLive []string

	for _, k := range m.accounts.Keys() {
		if rg, _, ok := strings.Cut(k, "/"); ok && strings.EqualFold(rg, resourceGroup) {
			if a, exists := m.accounts.Get(k); exists {
				purgedLive = append(purgedLive, a.Name)
			}

			m.accounts.Delete(k)
		}
	}

	purgeGroupKeysExceptAccounts(m.accountKeys, resourceGroup, preserved)
	purgeGroupKeysExceptAccounts(m.deployments, resourceGroup, preserved)
	purgeGroupKeysExceptAccounts(m.projects, resourceGroup, preserved)
	purgeGroupKeysExceptAccounts(m.raiPolicies, resourceGroup, preserved)
	purgeGroupKeysExceptAccounts(m.raiBlocklists, resourceGroup, preserved)
	purgeGroupKeysExceptAccounts(m.raiBlocklistItems, resourceGroup, preserved)
	purgeGroupKeysExceptAccounts(m.commitmentPlans, resourceGroup, preserved)
	purgeGroupKeysExceptAccounts(m.privateEndpoints, resourceGroup, preserved)
	purgeGroupKeysExceptAccounts(m.accountConnections, resourceGroup, preserved)
	purgeGroupKeysExceptAccounts(m.projectConnections, resourceGroup, preserved)

	for _, name := range purgedLive {
		if !m.hasAnyAccountWithNameLocked(name) {
			m.purgeAccountDataPlaneLocked(name)
		}
	}
}

// purgeGroupKeysExceptAccounts deletes every entry in resourceGroup whose
// account segment is not in preserved (both compared case-insensitively).
func purgeGroupKeysExceptAccounts[V any](store *memstore.Store[V], resourceGroup string, preserved map[string]struct{}) {
	for _, k := range store.Keys() {
		rg, rest, ok := strings.Cut(k, "/")
		if !ok || !strings.EqualFold(rg, resourceGroup) {
			continue
		}

		acct, _, _ := strings.Cut(rest, "/")
		if _, keep := preserved[strings.ToLower(acct)]; keep {
			continue
		}

		store.Delete(k)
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
