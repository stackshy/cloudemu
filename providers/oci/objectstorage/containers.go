package objectstorage

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds implements scope.Holder with the buckets.
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return containers.HeldByCompartment(m.buckets, in, func(v *bucketData) (scope.Scope, string) {
		return scope.Scope{Compartment: v.CompartmentID}, v.ID
	}), nil
}
