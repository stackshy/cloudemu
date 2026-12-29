package memorystore

import (
	"cmp"
	"context"
	"encoding/json"
	"path"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	verbCreate   = "create"
	verbUpdate   = "update"
	verbDelete   = "delete"
	verbUpgrade  = "upgrade"
	verbFailover = "failover"
	verbExport   = "export"
	verbImport   = "import"
)

// The describe functions of the methods marked //cloudemu:operation.
// RescheduleMaintenance never succeeds here, so it leaves none.

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createCacheOperation(ctx context.Context, _ driver.CacheConfig, out *driver.CacheInfo) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, verbCreate, out)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) updateCacheOperation(ctx context.Context, _ driver.CacheConfig, out *driver.CacheInfo) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, verbUpdate, out)
}

// deleteCacheOperation is in the default location for a library call: the
// deleted instance took its own with it.
func (m *Mock) deleteCacheOperation(ctx context.Context, name string) (opdriver.Start, bool) {
	id, _ := splitName(name)

	return m.operation(ctx, verbDelete, m.opts.ProjectID, m.opts.Region, id, nil), true
}

func (m *Mock) upgradeRedisVersionOperation(ctx context.Context, _, _ string, out *driver.CacheInfo) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, verbUpgrade, out)
}

func (m *Mock) failoverCacheOperation(ctx context.Context, _, _ string, out *driver.CacheInfo) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, verbFailover, out)
}

func (m *Mock) exportCacheOperation(ctx context.Context, _, _ string, out *driver.CacheInfo) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, verbExport, out)
}

func (m *Mock) importCacheOperation(ctx context.Context, _, _ string, out *driver.CacheInfo) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, verbImport, out)
}

func (m *Mock) instanceOperation(ctx context.Context, verb string, out *driver.CacheInfo) (opdriver.Start, bool) {
	info := *out
	info.PrimaryKey = "" // the AUTH string: no operation reports it

	raw, err := json.Marshal(info)
	if err != nil {
		return opdriver.Start{}, false
	}

	project := cmp.Or(info.Scope.Project, m.opts.ProjectID)
	location := cmp.Or(info.Tags[driver.RedisLocationTag], m.opts.Region)

	return m.operation(ctx, verb, project, location, path.Base(info.Name), raw), true
}

// operation describes the operation that did verb on an instance. It is in
// the location the request addressed, or the given one for a library call.
func (m *Mock) operation(ctx context.Context, verb, project, location, instance string, result json.RawMessage) opdriver.Start {
	parent := scope.LocationOr(ctx, project, location)

	return opdriver.Start{
		Name:    parent + "/operations/" + idgen.GCPOperationID(m.opts.Clock.Now()),
		Service: driver.RedisOperationService,
		Parent:  parent,
		Type:    verb,
		Target:  parent + "/instances/" + instance,
		Result:  result,
	}
}
