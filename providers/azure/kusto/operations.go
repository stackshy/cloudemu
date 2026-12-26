package kusto

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const providerNamespace = "Microsoft.Kusto"

// The describe functions of the methods marked //cloudemu:operation: the
// operation ARM answers each call with.

func operation(ref driver.ClusterRef, location, verb, child string) opdriver.Start {
	loc := strings.ToLower(strings.ReplaceAll(location, " ", ""))

	return opdriver.ARMStart(idgen.AzureOperationPath(ref.Subscription, loc, providerNamespace, idgen.UUID()), providerNamespace, verb,
		idgen.AzureID(ref.Subscription, ref.ResourceGroup, providerNamespace, "clusters", ref.Name)+child)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (*Mock) createOrUpdateClusterOperation(
	_ context.Context, ref driver.ClusterRef, _ driver.ClusterInput, out *driver.Cluster, _ bool,
) (opdriver.Start, bool) {
	return operation(ref, out.Location, "createOrUpdate", ""), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (*Mock) updateClusterOperation(
	_ context.Context, ref driver.ClusterRef, _ driver.ClusterInput, out *driver.Cluster,
) (opdriver.Start, bool) {
	return operation(ref, out.Location, "update", ""), true
}

func (*Mock) deleteClusterOperation(_ context.Context, ref driver.ClusterRef, existed bool) (opdriver.Start, bool) {
	return operation(ref, "global", "delete", ""), existed
}

func (m *Mock) startClusterOperation(_ context.Context, ref driver.ClusterRef) (opdriver.Start, bool) {
	return operation(ref, m.location(ref), "start", ""), true
}

func (m *Mock) stopClusterOperation(_ context.Context, ref driver.ClusterRef) (opdriver.Start, bool) {
	return operation(ref, m.location(ref), "stop", ""), true
}

func (m *Mock) createOrUpdateDatabaseOperation(
	_ context.Context, cluster driver.ClusterRef, name string, _ driver.DatabaseInput, _ *driver.Database, _ bool,
) (opdriver.Start, bool) {
	return operation(cluster, m.location(cluster), "createOrUpdate", "/databases/"+name), true
}

func (m *Mock) updateDatabaseOperation(
	_ context.Context, cluster driver.ClusterRef, name string, _ driver.DatabaseInput, _ *driver.Database,
) (opdriver.Start, bool) {
	return operation(cluster, m.location(cluster), "update", "/databases/"+name), true
}

func (m *Mock) deleteDatabaseOperation(
	_ context.Context, cluster driver.ClusterRef, name string, existed bool,
) (opdriver.Start, bool) {
	return operation(cluster, m.location(cluster), "delete", "/databases/"+name), existed
}

// location is the location of a cluster, which may have been deleted since.
func (m *Mock) location(ref driver.ClusterRef) string {
	c, _ := m.clusters.Get(clusterKey(ref))

	return c.Cluster.Location
}
