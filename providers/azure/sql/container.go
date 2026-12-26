package sql

import (
	"cmp"
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a server or managed instance in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return cmp.Or(
		containers.HeldValue(m.clusters, in, "Microsoft.Sql", "servers", func(v *rdsdriver.Cluster) (scope.Scope, string) {
			return v.Scope, v.ID
		}),
		containers.HeldValue(m.managedInstances, in, "Microsoft.Sql", "managedInstances",
			func(v *rdsdriver.ManagedInstance) (scope.Scope, string) { return v.Scope, v.Name }),
	), nil
}

// serverScope is the subscription and resource group of the logical server id.
func (m *Mock) serverScope(id string) scope.Scope {
	c, _ := m.clusters.Get(id)

	return c.Scope
}

func (m *Mock) managedInstanceScope(name string) scope.Scope {
	mi, _ := m.managedInstances.Get(name)

	return mi.Scope
}

// serverOf splits the id of a portable instance, which is a database, into the
// server and the name.
func (m *Mock) serverOf(id string) (server, name string) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	inst, err := m.lookupInstance(id)
	if err != nil {
		return "", ""
	}

	return inst.ClusterID, inst.ID
}
