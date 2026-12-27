package synapse

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

const (
	devSuffix = ".dev.azuresynapse.net"
	sqlSuffix = ".sql.azuresynapse.net"
)

// CreateOrUpdateWorkspace creates or replaces a workspace and keeps its
// children.
//
//cloudemu:operation arm
func (m *Mock) CreateOrUpdateWorkspace(
	_ context.Context, ref driver.WorkspaceRef, in *driver.WorkspaceInput,
) (*driver.Workspace, bool, error) {
	var out driver.Workspace

	for {
		found := m.workspaces.Update(workspaceKey(ref), func(d *workspaceData) *workspaceData {
			d.replace(in)
			out = d.Workspace.Clone()

			return d
		})
		if found {
			return &out, false, nil
		}

		// Another create or delete of the name can land in between; then the
		// next round sees it.
		fresh := newWorkspace(ref)
		fresh.replace(in)

		if out = fresh.Workspace.Clone(); m.workspaces.SetIfAbsent(workspaceKey(ref), fresh) {
			return &out, true, nil
		}
	}
}

func newWorkspace(ref driver.WorkspaceRef) *workspaceData {
	host := strings.ToLower(ref.Name)

	return &workspaceData{
		Workspace: driver.Workspace{
			ID:                idgen.AzureID(ref.Subscription, ref.ResourceGroup, "Microsoft.Synapse", "workspaces", ref.Name),
			Subscription:      ref.Subscription,
			ResourceGroup:     ref.ResourceGroup,
			Name:              ref.Name,
			ProvisioningState: provisioningSucceeded,
			ConnectivityEndpoints: map[string]string{
				"web":         "https://web.azuresynapse.net?workspace=" + host,
				"dev":         "https://" + host + devSuffix,
				"sqlOnDemand": host + "-ondemand" + sqlSuffix,
				"sql":         host + sqlSuffix,
			},
			WorkspaceUID: workspaceUID(ref),
		},
		SQLPools:            map[string]driver.SQLPool{},
		BigDataPools:        map[string]driver.BigDataPool{},
		IntegrationRuntimes: map[string]driver.IntegrationRuntime{},
		SQLControl:          driver.SettingDisabled,
		FirewallRules:       map[string]driver.FirewallRule{},
	}
}

// workspaceUID derives a GUID from the workspace's full name, so it is the
// same on every read and after a restore.
func workspaceUID(ref driver.WorkspaceRef) string {
	sum := sha256.Sum256([]byte(workspaceKey(ref)))
	h := hex.EncodeToString(sum[:])

	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// replace sets every settable field.
func (d *workspaceData) replace(in *driver.WorkspaceInput) {
	ws := &d.Workspace
	ws.Location = in.Location
	ws.Tags = maps.Clone(in.Tags)
	ws.Identity = slices.Clone(in.Identity)
	ws.DefaultDataLakeStorage = cloneStorage(in.DefaultDataLakeStorage)
	ws.SQLAdministratorLogin = in.SQLAdministratorLogin
	ws.ManagedResourceGroupName = in.ManagedResourceGroupName
	ws.ManagedVirtualNetwork = in.ManagedVirtualNetwork
	ws.PublicNetworkAccess = in.PublicNetworkAccess
}

func cloneStorage(in *driver.DataLakeStorage) *driver.DataLakeStorage {
	if in == nil {
		return nil
	}

	out := in.Clone()

	return &out
}

// UpdateWorkspace changes only the fields the input sets.
//
//cloudemu:operation arm
func (m *Mock) UpdateWorkspace(
	_ context.Context, ref driver.WorkspaceRef, in *driver.WorkspaceInput,
) (*driver.Workspace, error) {
	var out driver.Workspace

	found := m.workspaces.Update(workspaceKey(ref), func(d *workspaceData) *workspaceData {
		d.merge(in)
		out = d.Workspace.Clone()

		return d
	})
	if !found {
		return nil, workspaceNotFound(ref.Name)
	}

	return &out, nil
}

func (d *workspaceData) merge(in *driver.WorkspaceInput) {
	ws := &d.Workspace

	if in.Tags != nil {
		ws.Tags = maps.Clone(in.Tags)
	}

	if len(in.Identity) > 0 {
		ws.Identity = slices.Clone(in.Identity)
	}

	if in.DefaultDataLakeStorage != nil {
		ws.DefaultDataLakeStorage = cloneStorage(in.DefaultDataLakeStorage)
	}

	setIfGiven(&ws.Location, in.Location)
	setIfGiven(&ws.ManagedResourceGroupName, in.ManagedResourceGroupName)
	setIfGiven(&ws.ManagedVirtualNetwork, in.ManagedVirtualNetwork)
	setIfGiven(&ws.PublicNetworkAccess, in.PublicNetworkAccess)
}

func setIfGiven(dst *string, v string) {
	if v != "" {
		*dst = v
	}
}

// GetWorkspace returns one workspace.
func (m *Mock) GetWorkspace(_ context.Context, ref driver.WorkspaceRef) (*driver.Workspace, error) {
	d, ok := m.workspaces.Get(workspaceKey(ref))
	if !ok {
		return nil, workspaceNotFound(ref.Name)
	}

	out := d.Workspace.Clone()

	return &out, nil
}

// DeleteWorkspace deletes a workspace with its pools and integration runtimes.
//
//cloudemu:operation arm
func (m *Mock) DeleteWorkspace(ctx context.Context, ref driver.WorkspaceRef) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, ref.Subscription, ref.ResourceGroup, "Microsoft.Synapse/workspaces", ref.Name)

	return m.workspaces.Delete(workspaceKey(ref)), nil
}

// ListWorkspaces returns a resource group's workspaces, or a subscription's
// when resourceGroup is empty.
func (m *Mock) ListWorkspaces(_ context.Context, subscription, resourceGroup string) ([]driver.Workspace, error) {
	out := make([]driver.Workspace, 0)

	for _, d := range m.workspaces.SortedValues() {
		if !strings.EqualFold(d.Workspace.Subscription, subscription) {
			continue
		}

		if resourceGroup == "" || strings.EqualFold(d.Workspace.ResourceGroup, resourceGroup) {
			out = append(out, d.Workspace.Clone())
		}
	}

	return out, nil
}

// Purge deletes every workspace of a resource group.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	for key, d := range m.workspaces.All() {
		sc := scope.Scope{Subscription: d.Workspace.Subscription, ResourceGroup: d.Workspace.ResourceGroup}
		if sc.InResourceGroup(in.Subscription, in.ResourceGroup) {
			m.workspaces.Delete(key)
		}
	}

	return nil
}
