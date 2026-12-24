package postgresflex

import (
	"cmp"
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// Replication roles of a flexible server.
const (
	rolePrimary         = "Primary"
	roleAsyncReplica    = "AsyncReplica"
	roleGeoAsyncReplica = "GeoAsyncReplica"

	publicNetworkEnabled = "Enabled"
)

var _ rdsdriver.ReplicaPromotion = (*Mock)(nil)

// joinReplicationLocked sets the replication role of a new server. A read
// replica takes the version, login, sku and storage of its source unless the
// request names them; a replica in another region is a geo replica. The caller
// holds the write lock.
func (m *Mock) joinReplicationLocked(inst *rdsdriver.Instance, cfg *rdsdriver.InstanceConfig) {
	inst.ReplicationRole = rolePrimary

	if cfg.ReadReplicaSource == "" {
		return
	}

	inst.ReplicationRole = roleAsyncReplica
	inst.ReadReplicaSource = cfg.ReadReplicaSource

	source, ok := m.instances.Get(cfg.ReadReplicaSource)
	if !ok {
		return
	}

	if !strings.EqualFold(source.Location, inst.Location) {
		inst.ReplicationRole = roleGeoAsyncReplica
	}

	inst.EngineVersion = cmp.Or(cfg.EngineVersion, source.EngineVersion)
	inst.MasterUsername = cmp.Or(cfg.MasterUsername, source.MasterUsername)
	inst.InstanceClass = cmp.Or(cfg.InstanceClass, source.InstanceClass)
	inst.SKUTier = cmp.Or(cfg.SKUTier, source.SKUTier)
	inst.AllocatedStorage = cmp.Or(cfg.AllocatedStorage, source.AllocatedStorage)

	// With a real engine the replica serves the data of its source, so it takes
	// the source's address and gets no database of its own.
	if m.opts.DatabaseEngine != nil && hasEngineAddress(&source) {
		inst.Endpoint, inst.Port = source.Endpoint, source.Port
	}
}

// hasEngineAddress reports whether inst already has the address of a real
// database instead of its Azure host name.
func hasEngineAddress(inst *rdsdriver.Instance) bool {
	return inst.Endpoint != flexibleServerEndpoint(inst.ID)
}

// PromoteReplica turns a read replica into an independent server and drops it
// from the virtual endpoints of its source.
func (m *Mock) PromoteReplica(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, ok := m.instances.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "Postgres Flex server %q not found", id)
	}

	if inst.ReadReplicaSource == "" {
		return cerrors.Newf(cerrors.InvalidArgument, "server %q is not a read replica", id)
	}

	inst.ReadReplicaSource = ""
	inst.ReplicationRole = rolePrimary
	m.instances.Set(id, inst)
	m.dropMemberLocked(id)

	return nil
}
