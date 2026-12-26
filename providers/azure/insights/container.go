package insights

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/insights/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a resource in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	held := m.filter(func(r *driver.Resource) bool {
		return scope.Scope{Subscription: r.Subscription, ResourceGroup: r.ResourceGroup}.InResourceGroup(in.Subscription, in.ResourceGroup)
	})
	if len(held) == 0 {
		return "", nil
	}

	return idgen.AzureID(in.Subscription, in.ResourceGroup, ProviderOf(held[0].Type), held[0].Type, held[0].Name), nil
}

// AllResources returns every resource of every subscription, for the resource
// inventory.
func (m *Mock) AllResources() []driver.Resource {
	found := m.filter(func(*driver.Resource) bool { return true })
	for i := range found {
		found[i] = found[i].Clone()
	}

	return found
}

// ProviderOf returns the ARM namespace of a resource type of this service.
func ProviderOf(typ string) string {
	if strings.EqualFold(typ, driver.TypeSolutions) {
		return driver.ProviderOperations
	}

	return driver.ProviderInsights
}
