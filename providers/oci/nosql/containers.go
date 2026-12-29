package nosql

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds implements scope.Holder with the tables.
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return containers.HeldByCompartment(m.tables, in, func(v *tableData) (scope.Scope, string) { return v.Scope, v.ID }), nil
}
