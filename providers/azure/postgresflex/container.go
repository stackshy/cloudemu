package postgresflex

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a server in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.HeldValue(m.instances, in, "Microsoft.DBforPostgreSQL", "flexibleServers",
		func(v *rdsdriver.Instance) (scope.Scope, string) {
			return v.Scope, v.ID
		}), nil
}

// serverScope is the subscription and resource group of the server id.
func (m *Mock) serverScope(id string) scope.Scope {
	inst, _ := m.instances.Get(id)

	return inst.Scope
}
