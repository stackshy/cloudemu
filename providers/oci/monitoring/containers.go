package monitoring

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds implements scope.Holder with the alarms.
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return containers.HeldByCompartment(m.alarms, in, func(v *alarmRecord) (scope.Scope, string) { return v.place, v.id }), nil
}
