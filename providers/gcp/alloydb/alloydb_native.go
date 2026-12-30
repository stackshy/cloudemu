package alloydb

import (
	"context"
	"maps"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

var _ rdsdriver.AlloyDB = (*Mock)(nil)

// validInstanceType reports whether t is a recognized AlloyDB instance type.
func validInstanceType(t string) bool {
	switch t {
	case instanceTypePrimary, instanceTypeReadPool, instanceTypeSecondary:
		return true
	default:
		return false
	}
}

// validateInstanceConfig runs the lock-free validation for a new AlloyDB
// instance: name, cluster reference, instance type, and READ_POOL node count.
func validateInstanceConfig(cfg *rdsdriver.AlloyDBInstanceConfig, instType string) error {
	if err := validName("instance", cfg.ID); err != nil {
		return err
	}

	if cfg.ClusterID == "" {
		return cerrors.New(cerrors.InvalidArgument, "clusterId is required")
	}

	if !validInstanceType(instType) {
		return cerrors.Newf(cerrors.InvalidArgument, "invalid instance type %q", instType)
	}

	if instType == instanceTypeReadPool && cfg.NodeCount <= 0 {
		return cerrors.New(cerrors.InvalidArgument, "READ_POOL instance requires nodeCount > 0")
	}

	return nil
}

// checkNewInstance runs the under-lock preconditions for a new instance and
// returns its cluster. The caller holds m.mu.
func (m *Mock) checkNewInstance(
	cfg *rdsdriver.AlloyDBInstanceConfig, instType string,
) (rdsdriver.Cluster, error) {
	cluster, ok := m.clusters.Get(cfg.ClusterID)
	if !ok {
		return cluster, cerrors.Newf(cerrors.NotFound, "AlloyDB cluster %q not found", cfg.ClusterID)
	}

	if m.instances.Has(instanceKey(cfg.ClusterID, cfg.ID)) {
		return cluster, cerrors.Newf(cerrors.AlreadyExists,
			"AlloyDB instance %q already exists in cluster %q", cfg.ID, cfg.ClusterID)
	}

	if instType == instanceTypePrimary && m.clusterHasPrimary(cfg.ClusterID) {
		return cluster, cerrors.Newf(cerrors.FailedPrecondition,
			"AlloyDB cluster %q already has a PRIMARY instance", cfg.ClusterID)
	}

	if instType == instanceTypeSecondary && m.clusterExtra[cfg.ClusterID].ClusterType != clusterTypeSecondary {
		return cluster, cerrors.Newf(cerrors.FailedPrecondition,
			"SECONDARY instance requires a SECONDARY cluster; %q is %s",
			cfg.ClusterID, m.clusterExtra[cfg.ClusterID].ClusterType)
	}

	return cluster, nil
}

// clusterHasPrimary reports whether the cluster already has a PRIMARY instance.
// The caller holds m.mu.
func (m *Mock) clusterHasPrimary(cluster string) bool {
	prefix := cluster + "/"

	for key, extra := range m.instanceExtra {
		if hasPrefix(key, prefix) && extra.InstanceType == instanceTypePrimary {
			return true
		}
	}

	return false
}

// CreateAlloyDBCluster creates a PRIMARY cluster with AlloyDB-specific config.
//
//cloudemu:operation lro
//nolint:gocritic // cfg matches the AlloyDB capability signature.
func (m *Mock) CreateAlloyDBCluster(
	_ context.Context, cfg rdsdriver.AlloyDBClusterConfig,
) (*rdsdriver.Cluster, error) {
	if err := validName("cluster", cfg.ID); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.clusters.Get(cfg.ID); ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "AlloyDB cluster %q already exists", cfg.ID)
	}

	version := cfg.DatabaseVersion
	if version == "" {
		version = defaultDatabaseVersion
	}

	location := m.locationOr(cfg.Location)

	policy, err := newBackupPolicy(cfg.AutomatedBackupPolicy, location)
	if err != nil {
		return nil, err
	}

	cluster := rdsdriver.Cluster{
		ID:              cfg.ID,
		ARN:             m.clusterNameIn(location, cfg.ID),
		Engine:          "alloydb-postgresql",
		EngineVersion:   version,
		MasterUsername:  cfg.InitialUser,
		Endpoint:        m.clusterNameIn(location, cfg.ID) + ".alloydb",
		Port:            defaultPort,
		State:           rdsdriver.StateAvailable,
		SubnetGroupName: cfg.Network,
		CreatedAt:       m.opts.Clock.Now().UTC(),
		Tags:            copyTags(cfg.Tags),
	}

	m.clusters.Set(cfg.ID, cluster)
	m.clusterExtra[cfg.ID] = clusterExtra{
		ClusterType:            clusterTypePrimary,
		DatabaseVersion:        version,
		Network:                cfg.Network,
		AutomatedBackupEnabled: cfg.AutomatedBackupEnabled,
		ContinuousBackup:       cfg.ContinuousBackup,
		MaintenanceDay:         cfg.MaintenanceDay,
		DisplayName:            cfg.DisplayName,
		Location:               cfg.Location,
		AllocatedIPRange:       cfg.AllocatedIPRange,
		AutomatedBackupPolicy:  policy,
	}

	if cfg.InitialUser != "" {
		key := childKey(cfg.ID, cfg.InitialUser)
		m.users.Set(key, rdsdriver.User{Instance: cfg.ID, Name: cfg.InitialUser, Host: "%"})
	}

	m.initialPasswords[cfg.ID] = cfg.InitialPassword

	out := cloneCluster(cluster)

	return &out, nil
}

// CreateSecondaryCluster creates a cross-region SECONDARY cluster from a PRIMARY.
//
//cloudemu:operation lro
func (m *Mock) CreateSecondaryCluster(
	_ context.Context, cfg rdsdriver.SecondaryClusterConfig,
) (*rdsdriver.Cluster, error) {
	if err := validName("cluster", cfg.ID); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	primary, ok := m.clusters.Get(cfg.PrimaryCluster)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "AlloyDB primary cluster %q not found", cfg.PrimaryCluster)
	}

	if m.clusterExtra[cfg.PrimaryCluster].ClusterType != clusterTypePrimary {
		return nil, cerrors.Newf(cerrors.FailedPrecondition,
			"cluster %q is not a PRIMARY; cannot create a secondary from it", cfg.PrimaryCluster)
	}

	if _, ok := m.clusters.Get(cfg.ID); ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "AlloyDB cluster %q already exists", cfg.ID)
	}

	location := m.locationOr(cfg.Location)

	cluster := rdsdriver.Cluster{
		ID:            cfg.ID,
		ARN:           m.clusterNameIn(location, cfg.ID),
		Engine:        primary.Engine,
		EngineVersion: primary.EngineVersion,
		Endpoint:      m.clusterNameIn(location, cfg.ID) + ".alloydb",
		Port:          defaultPort,
		State:         rdsdriver.StateAvailable,
		CreatedAt:     m.opts.Clock.Now().UTC(),
		Tags:          copyTags(cfg.Tags),
	}

	m.clusters.Set(cfg.ID, cluster)
	m.clusterExtra[cfg.ID] = clusterExtra{
		ClusterType:     clusterTypeSecondary,
		DatabaseVersion: primary.EngineVersion,
		PrimaryCluster:  cfg.PrimaryCluster,
		Location:        cfg.Location,
	}

	out := cloneCluster(cluster)

	return &out, nil
}

// PromoteCluster promotes a SECONDARY cluster to PRIMARY (standalone).
//
//cloudemu:operation lro
func (m *Mock) PromoteCluster(_ context.Context, id string) (*rdsdriver.Cluster, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	cluster, ok := m.clusters.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "AlloyDB cluster %q not found", id)
	}

	extra := m.clusterExtra[id]
	if extra.ClusterType != clusterTypeSecondary {
		return nil, cerrors.Newf(cerrors.FailedPrecondition, "cluster %q is not a SECONDARY", id)
	}

	extra.ClusterType = clusterTypePrimary
	extra.PrimaryCluster = ""
	extra.UpdatedAt = m.opts.Clock.Now().UTC()
	m.clusterExtra[id] = extra

	out := cloneCluster(cluster)

	return &out, nil
}

// CreateAlloyDBInstance creates an instance of the given type under a cluster.
//
//cloudemu:operation lro
//nolint:gocritic // cfg matches the AlloyDB capability signature.
func (m *Mock) CreateAlloyDBInstance(
	ctx context.Context, cfg rdsdriver.AlloyDBInstanceConfig,
) (*rdsdriver.Instance, error) {
	instType := cfg.InstanceType
	if instType == "" {
		instType = instanceTypePrimary
	}

	if err := validateInstanceConfig(&cfg, instType); err != nil {
		return nil, err
	}

	release := m.engineOps.HoldKeys(ctx, cfg.ClusterID)
	defer release()

	inst, extra, err := m.planInstance(&cfg, instType)
	if err != nil {
		return nil, err
	}

	out, err := m.addInstance(ctx, &inst, &extra)
	if err != nil {
		return nil, err
	}

	release()
	m.emitInstanceMetrics(ctx, out.ClusterID, out.ID, cpuMetricRunning, connRunning)

	return out, nil
}

// planInstance builds the instance cfg describes, or says why its cluster
// cannot take it.
func (m *Mock) planInstance(cfg *rdsdriver.AlloyDBInstanceConfig, instType string) (rdsdriver.Instance, instanceExtra, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	cluster, err := m.checkNewInstance(cfg, instType)
	if err != nil {
		return rdsdriver.Instance{}, instanceExtra{}, err
	}

	cpu := cfg.CPUCount
	if cpu == 0 {
		cpu = defaultCPUCount
	}

	availability := cfg.AvailabilityType
	if availability == "" {
		availability = "REGIONAL"
	}

	zone := m.instanceZone(cfg.ClusterID, availability, cfg.GceZone)

	inst := rdsdriver.Instance{
		ID:               cfg.ID,
		ARN:              m.instanceName(cfg.ClusterID, cfg.ID),
		Engine:           cluster.Engine,
		EngineVersion:    cluster.EngineVersion,
		Endpoint:         m.instanceName(cfg.ClusterID, cfg.ID) + ".alloydb",
		Port:             defaultPort,
		State:            rdsdriver.StateAvailable,
		ClusterID:        cfg.ClusterID,
		AvailabilityZone: zone,
		CreatedAt:        m.opts.Clock.Now().UTC(),
		Tags:             copyTags(cfg.Tags),
	}

	return inst, instanceExtra{
		InstanceType:     instType,
		CPUCount:         cpu,
		NodeCount:        cfg.NodeCount,
		AvailabilityType: availability,
		IPAddress:        syntheticInstanceIP,
		GceZone:          zone,
		DatabaseFlags:    m.newInstanceFlags(cfg, instType),
	}, nil
}

// newInstanceFlags is the database flags a new instance starts with: a
// SECONDARY copies those of the primary cluster's PRIMARY instance, and the
// flags of cfg override them. Caller holds m.mu.
func (m *Mock) newInstanceFlags(cfg *rdsdriver.AlloyDBInstanceConfig, instType string) map[string]string {
	if instType != instanceTypeSecondary {
		return copyTags(cfg.DatabaseFlags)
	}

	flags := map[string]string{}
	prefix := m.clusterExtra[cfg.ClusterID].PrimaryCluster + "/"

	for key, extra := range m.instanceExtra {
		if hasPrefix(key, prefix) && extra.InstanceType == instanceTypePrimary {
			maps.Copy(flags, extra.DatabaseFlags)
		}
	}

	maps.Copy(flags, cfg.DatabaseFlags)

	return flags
}

// addInstance stores a new instance in its cluster. With an engine wired it is
// first backed with a real Postgres, whose reachable host replaces the synthetic
// IP. The caller holds the cluster's engine key.
func (m *Mock) addInstance(ctx context.Context, inst *rdsdriver.Instance, extra *instanceExtra) (*rdsdriver.Instance, error) {
	host, err := m.provisionInstanceEngine(ctx, inst.ClusterID, inst.ID)
	if err != nil {
		return nil, err
	}

	if host != "" {
		extra.IPAddress = host
		inst.Endpoint = host
	}

	m.storeInstance(inst, extra)

	out := cloneInstance(*inst)

	return &out, nil
}

// storeInstance records an instance and lists it as a member of its cluster.
func (m *Mock) storeInstance(inst *rdsdriver.Instance, extra *instanceExtra) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := instanceKey(inst.ClusterID, inst.ID)
	m.instances.Set(key, *inst)
	m.instanceExtra[key] = *extra

	if cluster, ok := m.clusters.Get(inst.ClusterID); ok {
		cluster.Members = append(slices.Clone(cluster.Members), inst.ID)
		m.clusters.Set(inst.ClusterID, cluster)
	}
}

// instanceZone is the zone an instance serves from: the requested gceZone,
// else for a ZONAL instance the first zone of its cluster's region (real
// AlloyDB picks a zone with capacity), else the region itself. Caller holds m.mu.
func (m *Mock) instanceZone(clusterID, availability, requested string) string {
	if requested != "" {
		return requested
	}

	region := m.clusterLocation(clusterID)
	if availability == availabilityZonal {
		return region + "-a"
	}

	return region
}

// FailoverInstance triggers a failover of the cluster's PRIMARY instance. Real
// AlloyDB failover is valid only on a PRIMARY, so a READ_POOL/SECONDARY target
// is rejected. The instance stays available otherwise.
//
//cloudemu:operation lro
func (m *Mock) FailoverInstance(_ context.Context, clusterID, instanceID string) (*rdsdriver.Instance, error) {
	return m.instanceAction(clusterID, instanceID, true)
}

// RestartInstance restarts an instance (the instances.restart action), valid on
// any instance type.
//
//cloudemu:operation lro
func (m *Mock) RestartInstance(_ context.Context, clusterID, instanceID string) (*rdsdriver.Instance, error) {
	return m.instanceAction(clusterID, instanceID, false)
}

func (m *Mock) instanceAction(clusterID, instanceID string, requirePrimary bool) (*rdsdriver.Instance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := instanceKey(clusterID, instanceID)

	inst, ok := m.instances.Get(key)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "AlloyDB instance %q not found in cluster %q", instanceID, clusterID)
	}

	if requirePrimary && m.instanceExtra[key].InstanceType != instanceTypePrimary {
		return nil, cerrors.Newf(cerrors.FailedPrecondition,
			"failover is only valid on a PRIMARY instance; %q is %s", instanceID, m.instanceExtra[key].InstanceType)
	}

	out := cloneInstance(inst)

	return &out, nil
}

// AlloyDBClusterInfo returns the AlloyDB-native attributes of a cluster.
func (m *Mock) AlloyDBClusterInfo(_ context.Context, id string) (*rdsdriver.AlloyDBClusterInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	c, ok := m.clusters.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "AlloyDB cluster %q not found", id)
	}

	e := m.clusterExtra[id]

	// A cluster not yet modified reports its creation time as the update time,
	// matching real AlloyDB where updateTime == createTime on a fresh resource.
	updated := e.UpdatedAt
	if updated.IsZero() {
		updated = c.CreatedAt
	}

	return &rdsdriver.AlloyDBClusterInfo{
		ClusterType:            e.ClusterType,
		DatabaseVersion:        e.DatabaseVersion,
		Network:                e.Network,
		AutomatedBackupEnabled: e.AutomatedBackupEnabled,
		ContinuousBackup:       e.ContinuousBackup,
		MaintenanceDay:         e.MaintenanceDay,
		PrimaryCluster:         e.PrimaryCluster,
		AllocatedIPRange:       e.AllocatedIPRange,
		AutomatedBackupPolicy:  cloneBackupPolicy(e.AutomatedBackupPolicy),
		UID:                    idgen.SyntheticGUID(c.ARN),
		DisplayName:            e.DisplayName,
		CreateTime:             c.CreatedAt,
		UpdateTime:             updated,
	}, nil
}

// AlloyDBInstanceInfo returns the AlloyDB-native attributes of an instance.
func (m *Mock) AlloyDBInstanceInfo(
	_ context.Context, clusterID, instanceID string,
) (*rdsdriver.AlloyDBInstanceInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	key := instanceKey(clusterID, instanceID)

	inst, ok := m.instances.Get(key)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "AlloyDB instance %q not found in cluster %q", instanceID, clusterID)
	}

	e := m.instanceExtra[key]

	updated := e.UpdatedAt
	if updated.IsZero() {
		updated = inst.CreatedAt
	}

	return &rdsdriver.AlloyDBInstanceInfo{
		InstanceType:     e.InstanceType,
		CPUCount:         e.CPUCount,
		NodeCount:        e.NodeCount,
		AvailabilityType: e.AvailabilityType,
		IPAddress:        e.IPAddress,
		GceZone:          e.GceZone,
		DatabaseFlags:    copyTags(e.DatabaseFlags),
		CreateTime:       inst.CreatedAt,
		UpdateTime:       updated,
	}, nil
}
