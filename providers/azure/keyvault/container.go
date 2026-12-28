package keyvault

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// Holds returns the id of a vault in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.Held(m.armVaults, in, "Microsoft.KeyVault", "vaults", func(v *driver.KVVaultInfo) (scope.Scope, string) {
		return v.Scope, v.Name
	}), nil
}

// vaultScope is the subscription and resource group of the vault name.
func (m *Mock) vaultScope(name string) scope.Scope {
	if v, ok := m.armVaults.Get(name); ok {
		return v.Scope
	}

	return scope.Scope{}
}
