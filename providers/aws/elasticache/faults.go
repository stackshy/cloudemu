package elasticache

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// newFault builds an error whose reason is the ElastiCache fault code.
func newFault(kind cerrors.Code, code, format string, args ...any) *cerrors.Error {
	return cerrors.NewReasonf(kind, code, format, args...)
}

func cacheNotFound(name string) *cerrors.Error {
	return newFault(cerrors.NotFound, cachedriver.FaultCacheClusterNotFound, "cache cluster %q not found", name)
}

func cacheAlreadyExists(name string) *cerrors.Error {
	return newFault(cerrors.AlreadyExists, cachedriver.FaultCacheClusterAlreadyExists, "cache cluster %q already exists", name)
}

// cacheInvalidState reports a mutating call on a cache cluster whose status
// does not allow it (it is still being created or is being deleted).
func cacheInvalidState(name, status string) *cerrors.Error {
	return newFault(cerrors.FailedPrecondition, cachedriver.FaultInvalidCacheClusterState,
		"cache cluster %q is not available (status %s)", name, status)
}

func rgNotFound(id string) *cerrors.Error {
	return newFault(cerrors.NotFound, cachedriver.FaultReplicationGroupNotFound, "replication group %q not found", id)
}

func rgAlreadyExists(id string) *cerrors.Error {
	return newFault(cerrors.AlreadyExists, cachedriver.FaultReplicationGroupAlreadyExists,
		"replication group %q already exists", id)
}

func rgInvalidState(id, status string) *cerrors.Error {
	return newFault(cerrors.FailedPrecondition, cachedriver.FaultInvalidReplicationGroupState,
		"replication group %q is not available (status %s)", id, status)
}

func subnetGroupNotFound(name string) *cerrors.Error {
	return newFault(cerrors.NotFound, cachedriver.FaultCacheSubnetGroupNotFound, "cache subnet group %q not found", name)
}

func parameterGroupNotFound(name string) *cerrors.Error {
	return newFault(cerrors.NotFound, cachedriver.FaultCacheParameterGroupNotFound, "cache parameter group %q not found", name)
}

func snapshotNotFound(name string) *cerrors.Error {
	return newFault(cerrors.NotFound, cachedriver.FaultSnapshotNotFound, "snapshot %q not found", name)
}

func snapshotAlreadyExists(name string) *cerrors.Error {
	return newFault(cerrors.AlreadyExists, cachedriver.FaultSnapshotAlreadyExists, "snapshot %q already exists", name)
}
