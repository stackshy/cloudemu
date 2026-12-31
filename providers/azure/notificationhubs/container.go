package notificationhubs

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a hub in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.Held(m.topics, in, "Microsoft.NotificationHubs", "namespaces/notificationHubs",
		func(v *topicData) (scope.Scope, string) {
			return v.info.Scope, v.info.Name
		}), nil
}

// armID is the ARM id of the namespace or hub name, or "".
func (m *Mock) armID(name string) string {
	if td, ok := m.getTopic(name); ok {
		return m.topicResourceID(td)
	}

	return ""
}
