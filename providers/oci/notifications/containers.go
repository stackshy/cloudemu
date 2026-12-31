package notifications

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds implements scope.Holder with the topics. A subscription lives in the
// compartment of its topic.
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return containers.HeldByCompartment(m.topics, in, func(v *topicData) (scope.Scope, string) { return v.Scope, v.ID }), nil
}
