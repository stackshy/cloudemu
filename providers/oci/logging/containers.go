package logging

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds implements scope.Holder with the log groups.
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return containers.HeldByCompartment(m.groups, in, func(v *driver.OCILogGroup) (scope.Scope, string) {
		return scope.Scope{Compartment: v.CompartmentID}, v.ID
	}), nil
}
