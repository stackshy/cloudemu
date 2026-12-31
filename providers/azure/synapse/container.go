package synapse

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

// Holds returns the id of a workspace in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.Held(m.workspaces, in, "Microsoft.Synapse", "workspaces", func(v *workspaceData) (scope.Scope, string) {
		return scope.Scope{Subscription: v.Workspace.Subscription, ResourceGroup: v.Workspace.ResourceGroup}, v.Workspace.Name
	}), nil
}

// AllWorkspaces returns every workspace of every subscription, for the resource inventory.
func (m *Mock) AllWorkspaces() []driver.Workspace {
	stored := m.workspaces.SortedValues()
	out := make([]driver.Workspace, 0, len(stored))

	for i := range stored {
		out = append(out, stored[i].Workspace.Clone())
	}

	return out
}
