package containerinstances

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a container group in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.Held(m.groups, in, "Microsoft.ContainerInstance", "containerGroups", func(v *groupData) (scope.Scope, string) {
		return v.group.Scope, v.group.Name
	}), nil
}
