package ai

import (
	"cmp"
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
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
