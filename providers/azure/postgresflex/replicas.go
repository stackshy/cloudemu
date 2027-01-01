package postgresflex

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Replication roles of a flexible server.
const (
	rolePrimary      = "Primary"
	roleAsyncReplica = "AsyncReplica"
	// serverIDParts is the segment count of a flexible server resource id.
	serverIDParts       = 8
	roleGeoAsyncReplica = "GeoAsyncReplica"

	publicNetworkEnabled  = "Enabled"
	publicNetworkDisabled = "Disabled"
	tierBurstable         = "Burstable"

	// maxReplicas is the number of replicas one server can be the source of.
	maxReplicas = 5
	// minCascadeVersion is the first version whose replicas can have replicas.
	minCascadeVersion = 14
)

var _ rdsdriver.ReplicaPromotion = (*Mock)(nil)

func invalidReplica(format string, args ...any) error {
	return cerrors.NewReason(cerrors.InvalidArgument, reasonInvalidParameterValue, fmt.Sprintf(format, args...))
}

// replicasLocked returns the servers that replicate from source. The caller
// holds the lock.
func (m *Mock) replicasLocked(source string) []string {
	var out []string

	for _, id := range m.instances.Keys() {
		if inst, ok := m.instances.Get(id); ok && inst.ReadReplicaSource == source {
			out = append(out, id)
		}
	}

	return out
}

// replicaSourceLocked returns the server a new replica reads from, after the
// checks Azure documents for one. See
// https://learn.microsoft.com/azure/postgresql/read-replica/concepts-read-replicas.
func (m *Mock) replicaSourceLocked(cfg *rdsdriver.InstanceConfig) (*rdsdriver.Instance, error) {
	source, ok := m.instances.Get(cfg.ReadReplicaSource)
	if !ok || !source.Scope.VisibleIn(cfg.ReadReplicaSourceScope) {
		return nil, cerrors.Newf(cerrors.NotFound, "source server %q not found", cfg.ReadReplicaSource)
	}

	if strings.EqualFold(source.SKUTier, tierBurstable) || strings.EqualFold(cfg.SKUTier, tierBurstable) {
		return nil, invalidReplica("read replicas are not supported on the Burstable compute tier")
	}

	if len(m.replicasLocked(source.ID)) >= maxReplicas {
		return nil, invalidReplica("server %q already has %d read replicas, the maximum", source.ID, maxReplicas)
	}

	return &source, m.checkCascadeLocked(&source)
}

// checkCascadeLocked refuses a replica of a replica below the documented version
// and beyond the second level.
func (m *Mock) checkCascadeLocked(source *rdsdriver.Instance) error {
	if source.ReadReplicaSource == "" {
		return nil
	}

	if major, _ := parametersFor(source); major < minCascadeVersion {
		return invalidReplica("a replica of a replica needs PostgreSQL %d or later", minCascadeVersion)
	}

	if parent, ok := m.instances.Get(source.ReadReplicaSource); ok && parent.ReadReplicaSource != "" {
		return invalidReplica("server %q is a second-level replica and cannot have replicas", source.ID)
	}

	return nil
}

// joinReplicationLocked sets the replication role of a new server. A read
// replica takes the version, login, sku, storage and server parameters of its
// source; the request can name another size. A replica in another region is a
// geo replica. The caller holds the write lock.
func (m *Mock) joinReplicationLocked(inst *rdsdriver.Instance, cfg *rdsdriver.InstanceConfig) error {
	if cfg.ReadReplicaSource == "" {
		return nil
	}

	source, err := m.replicaSourceLocked(cfg)
	if err != nil {
		return err
	}

	inst.ReplicationRole, inst.ReplicaCapacity = roleAsyncReplica, 0
	inst.ReadReplicaSource, inst.ReadReplicaSourceScope = source.ID, source.Scope

	if !strings.EqualFold(source.Location, inst.Location) {
		inst.ReplicationRole = roleGeoAsyncReplica
	}

	inst.EngineVersion = cmp.Or(cfg.EngineVersion, source.EngineVersion)
	inst.MasterUsername = source.MasterUsername
	inst.InstanceClass = cmp.Or(cfg.InstanceClass, source.InstanceClass)
	inst.SKUTier = cmp.Or(cfg.SKUTier, source.SKUTier)
	inst.AllocatedStorage = cmp.Or(cfg.AllocatedStorage, source.AllocatedStorage)

	m.copyParametersLocked(source.ID, inst.ID)

	// With a real engine the replica serves the data of its source, so it takes
	// the source's address and gets no database of its own.
	if m.opts.DatabaseEngine != nil && hasEngineAddress(source) {
		inst.Endpoint, inst.Port, inst.DBName = source.Endpoint, source.Port, source.DBName
		inst.EngineDatabase = engineDatabase(source)
	}

	return nil
}

// copyParametersLocked gives a new replica the parameter values of its source.
// Later changes on either side stay separate.
func (m *Mock) copyParametersLocked(source, replica string) {
	for _, key := range m.configurations.Keys() {
		conf, ok := m.configurations.Get(key)
		if !ok || conf.Server != source {
			continue
		}

		conf.Server, conf.ARN = replica, m.childARN(replica, subConfigurations, conf.Name)
		conf.IsConfigPendingRestart = false
		m.configurations.Set(parameterKey(replica, conf.Name), conf)
	}
}

// hasEngineAddress reports whether inst already has the address of a real
// database instead of its Azure host name.
func hasEngineAddress(inst *rdsdriver.Instance) bool {
	return inst.Endpoint != flexibleServerEndpoint(inst.ID)
}

// engineDatabase returns the id the engine knows the database of inst by: its
// own, or that of the server it was a replica of.
func engineDatabase(inst *rdsdriver.Instance) string {
	return cmp.Or(inst.EngineDatabase, inst.ID)
}

// databaseUsedLocked reports whether a server uses the real database. The
// caller holds the lock.
func (m *Mock) databaseUsedLocked(database string) bool {
	for _, id := range m.instances.Keys() {
		if inst, ok := m.instances.Get(id); ok && engineDatabase(&inst) == database {
			return true
		}
	}

	return false
}

// promoteLocked makes a replica an independent server and drops it from the
// virtual endpoints of its source. The caller holds the write lock.
func (m *Mock) promoteLocked(inst *rdsdriver.Instance) {
	inst.ReadReplicaSource, inst.ReadReplicaSourceScope = "", scope.Scope{}
	inst.ReplicationRole, inst.ReplicaCapacity = rolePrimary, maxReplicas

	m.dropMemberLocked(inst.ID)
}

// PromoteReplica turns a read replica into an independent server.
//
//cloudemu:operation arm
func (m *Mock) PromoteReplica(ctx context.Context, id string) error {
	_, err := m.ModifyInstance(ctx, id, rdsdriver.ModifyInstanceInput{PromoteReplica: true})

	return err
}

// checkModify refuses the changes a read replica does not support. The password
// is that of the source, also in a request that promotes the replica.
func checkModify(inst *rdsdriver.Instance, input *rdsdriver.ModifyInstanceInput) error {
	replica := inst.ReadReplicaSource != ""

	if input.PromoteReplica && !replica {
		return cerrors.Newf(cerrors.InvalidArgument, "server %q is not a read replica", inst.ID)
	}

	if input.MasterUserPassword != "" && replica {
		return invalidReplica("the administrator password of the read replica %q cannot be changed: "+
			"promote it first, then change the password in a second request", inst.ID)
	}

	return nil
}

// resolveReplicaSource turns the ARM resource id of a source server into its
// name and scope. A plain server name stays as it is.
func resolveReplicaSource(cfg *rdsdriver.InstanceConfig) error {
	id := cfg.ReadReplicaSource
	if !strings.Contains(id, "/") {
		return nil
	}

	parts := strings.Split(strings.TrimPrefix(id, "/"), "/")
	if len(parts) != serverIDParts || !strings.EqualFold(parts[0], "subscriptions") ||
		!strings.EqualFold(parts[2], "resourceGroups") || !strings.EqualFold(parts[5], armProvider) ||
		!strings.EqualFold(parts[6], "flexibleServers") || parts[3] == "" || parts[serverIDParts-1] == "" {
		return invalidReplica("sourceServerResourceId %q is not the resource id of a flexible server.", id)
	}

	cfg.ReadReplicaSource = parts[serverIDParts-1]
	cfg.ReadReplicaSourceScope = scope.Scope{Subscription: parts[1], ResourceGroup: parts[3]}

	return nil
}
