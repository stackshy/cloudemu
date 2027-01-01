package vault

import (
	"cmp"
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds implements scope.Holder with the vaults, keys and secrets, also those
// pending deletion.
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return cmp.Or(
		containers.HeldByCompartment(m.vaults, in, func(v *vaultData) (scope.Scope, string) { return v.Scope, v.ID }),
		containers.HeldByCompartment(m.keys, in, func(k *keyData) (scope.Scope, string) { return k.Scope, k.ID }),
		containers.HeldByCompartment(m.secrets, in, func(s *secretData) (scope.Scope, string) { return s.Scope, s.ID }),
	), nil
}
