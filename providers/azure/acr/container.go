package acr

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a registry in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.Held(m.registries, in, "Microsoft.ContainerRegistry", "registries", func(v *registryData) (scope.Scope, string) {
		return scope.Scope{Subscription: v.reg.Subscription, ResourceGroup: v.reg.ResourceGroup}, v.reg.Name
	}), nil
}
