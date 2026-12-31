package memorystore

import (
	"context"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
)

const (
	minMemoryGB            = 1
	maxMemoryGB            = 300
	minReadReplicaMemoryGB = 5
	maxReadReplicas        = 5
	defaultReadReplicas    = 2
	minReadReplicaVersion  = redis50

	readReplicasEnabled  = "READ_REPLICAS_ENABLED"
	readReplicasDisabled = "READ_REPLICAS_DISABLED"

	autoRange          = "auto"
	maxSecondaryPrefix = 28

	persistenceDisabled  = "DISABLED"
	persistenceRDB       = "RDB"
	defaultSnapshotEvery = "TWENTY_FOUR_HOURS"
)

// resolveSpec checks a requested spec against the instance's tier and version
// and fills the defaults. old is the stored spec, nil on create. On update only
// the fields that change are checked, as the real API does.
func resolveSpec(req, old *driver.RedisSpec, tier, version string, now time.Time) (*driver.RedisSpec, error) {
	if req == nil && old != nil {
		return cloneSpec(old), nil
	}

	spec := requestedSpec(req, old)

	c := specChanges(spec, old)

	if c.memory {
		if err := checkMemory(spec.MemorySizeGB); err != nil {
			return nil, err
		}
	}

	if err := checkReadReplicas(spec, old, c, tier, version); err != nil {
		return nil, err
	}

	if c.replicas || c.mode {
		if err := resolveReplicaCount(spec, old == nil, tier); err != nil {
			return nil, err
		}
	}

	if err := checkRedisConfigs(spec, old, version); err != nil {
		return nil, err
	}

	persistence, err := resolvePersistence(spec.Persistence, old, now)
	spec.Persistence = persistence

	return spec, err
}

func checkMemory(gb int) error {
	if gb < minMemoryGB || gb > maxMemoryGB {
		return errors.Newf(errors.InvalidArgument, "memorySizeGb must be between %d and %d, got %d", minMemoryGB, maxMemoryGB, gb)
	}

	return nil
}

// requestedSpec copies a request, defaulting an absent one to the smallest
// instance and the read replicas mode to disabled.
func requestedSpec(req, old *driver.RedisSpec) *driver.RedisSpec {
	spec := &driver.RedisSpec{MemorySizeGB: minMemoryGB}
	if req != nil {
		spec = cloneSpec(req)
	}

	// "auto" asks for the range the instance already has, if any.
	if old != nil && spec.SecondaryIPRange == autoRange && old.SecondaryIPRange != "" {
		spec.SecondaryIPRange = old.SecondaryIPRange
	}

	if spec.ReadReplicasMode == "" {
		spec.ReadReplicasMode = readReplicasDisabled
	}

	return spec
}

// changes records which parts of a spec differ from the stored one. Every part
// counts as changed on create.
type changes struct {
	memory, mode, replicas bool
}

func specChanges(spec, old *driver.RedisSpec) changes {
	if old == nil {
		return changes{memory: true, mode: true, replicas: true}
	}

	return changes{
		memory:   spec.MemorySizeGB != old.MemorySizeGB,
		mode:     spec.ReadReplicasMode != old.ReadReplicasMode,
		replicas: spec.ReplicaCount != old.ReplicaCount,
	}
}

func checkReadReplicas(spec, old *driver.RedisSpec, c changes, tier, version string) error {
	enabling := c.mode && spec.ReadReplicasMode == readReplicasEnabled

	if c.mode && spec.ReadReplicasMode != readReplicasDisabled && !enabling {
		return errors.Newf(errors.InvalidArgument, "invalid readReplicasMode %q", spec.ReadReplicasMode)
	}

	if err := checkReplicaMode(spec, old, c, enabling); err != nil {
		return err
	}

	if spec.ReadReplicasMode != readReplicasEnabled || (!enabling && !c.memory) {
		return nil
	}

	return checkReplicaRequirements(spec, tier, version)
}

// checkReplicaRequirements checks what an instance with read replicas needs.
func checkReplicaRequirements(spec *driver.RedisSpec, tier, version string) error {
	switch {
	case tier != tierStandardHA:
		return errors.New(errors.InvalidArgument, "read replicas are only supported on STANDARD_HA instances")
	case !versionAtLeast(version, minReadReplicaVersion):
		return errors.Newf(errors.InvalidArgument, "read replicas need Redis 5.0 or later, the instance runs %s", version)
	case spec.MemorySizeGB < minReadReplicaMemoryGB:
		return errors.Newf(errors.InvalidArgument,
			"read replicas need memorySizeGb of at least %d, got %d", minReadReplicaMemoryGB, spec.MemorySizeGB)
	}

	return nil
}

// checkReplicaMode checks a change of readReplicasMode and secondaryIpRange.
func checkReplicaMode(spec, old *driver.RedisSpec, c changes, enabling bool) error {
	if old == nil {
		return nil
	}

	switch {
	case c.mode && old.ReadReplicasMode == readReplicasEnabled:
		return errors.New(errors.InvalidArgument, "read replicas cannot be disabled once they are enabled")
	case spec.SecondaryIPRange != old.SecondaryIPRange && !enabling:
		return errors.New(errors.InvalidArgument, "secondaryIpRange can only be set when read replicas are enabled")
	case enabling && spec.SecondaryIPRange == "":
		return errors.New(errors.InvalidArgument,
			"secondaryIpRange is required when enabling read replicas on an existing instance")
	}

	return checkSecondaryRange(spec.SecondaryIPRange)
}

// checkSecondaryRange takes "auto", an allocated range name, or a CIDR of /28
// or larger.
func checkSecondaryRange(r string) error {
	if !strings.Contains(r, "/") {
		return nil
	}

	prefix, err := netip.ParsePrefix(r)
	if err != nil || prefix.Bits() > maxSecondaryPrefix {
		return errors.Newf(errors.InvalidArgument, "secondaryIpRange %q must be a /28 or larger CIDR range", r)
	}

	return nil
}

// allocateSecondaryRange picks a /28 for an "auto" secondaryIpRange.
func allocateSecondaryRange(spec *driver.RedisSpec, name string) {
	if spec != nil && spec.SecondaryIPRange == autoRange {
		spec.SecondaryIPRange = privateBlock(name) + ".16/28"
	}
}

// replicaRange is the default and valid replicaCount range for an instance.
func replicaRange(tier, mode string) (want, lo, hi int) {
	switch {
	case tier == tierStandardHA && mode == readReplicasEnabled:
		return defaultReadReplicas, 1, maxReadReplicas
	case tier == tierStandardHA:
		return 1, 1, 1
	default:
		return 0, 0, 0
	}
}

// resolveReplicaCount applies the per-tier replicaCount rules. On create a zero
// count takes the default: 0 for BASIC, 1 for STANDARD_HA, 2 with read replicas.
func resolveReplicaCount(spec *driver.RedisSpec, create bool, tier string) error {
	want, lo, hi := replicaRange(tier, spec.ReadReplicasMode)

	if create && spec.ReplicaCount == 0 {
		spec.ReplicaCount = want
	}

	if spec.ReplicaCount < lo || spec.ReplicaCount > hi {
		return errors.Newf(errors.InvalidArgument,
			"replicaCount %d is out of range [%d-%d] for this instance", spec.ReplicaCount, lo, hi)
	}

	return nil
}

func resolvePersistence(req *driver.RedisPersistence, old *driver.RedisSpec, now time.Time) (*driver.RedisPersistence, error) {
	if req == nil || req.Mode == "" || req.Mode == "PERSISTENCE_MODE_UNSPECIFIED" || req.Mode == persistenceDisabled {
		return &driver.RedisPersistence{Mode: persistenceDisabled}, nil
	}

	if req.Mode != persistenceRDB {
		return nil, errors.Newf(errors.InvalidArgument, "invalid persistenceMode %q", req.Mode)
	}

	out := *req

	switch out.SnapshotPeriod {
	case "", "SNAPSHOT_PERIOD_UNSPECIFIED":
		out.SnapshotPeriod = defaultSnapshotEvery
	case "ONE_HOUR", "SIX_HOURS", "TWELVE_HOURS", defaultSnapshotEvery:
	default:
		return nil, errors.Newf(errors.InvalidArgument, "invalid rdbSnapshotPeriod %q", out.SnapshotPeriod)
	}

	start, err := snapshotStart(out.SnapshotStartTime, old, now)
	out.SnapshotStartTime = start

	return &out, err
}

// snapshotStart checks a requested RDB start time. Without one the stored time
// carries over, or the snapshots start now.
func snapshotStart(req string, old *driver.RedisSpec, now time.Time) (string, error) {
	if req != "" {
		if _, err := time.Parse(time.RFC3339, req); err != nil {
			return "", errors.New(errors.InvalidArgument, "rdbSnapshotStartTime must be an RFC 3339 timestamp")
		}

		return req, nil
	}

	if old != nil && old.Persistence != nil && old.Persistence.Mode == persistenceRDB {
		return old.Persistence.SnapshotStartTime, nil
	}

	return now.UTC().Format(time.RFC3339), nil
}

func cloneSpec(s *driver.RedisSpec) *driver.RedisSpec {
	if s == nil {
		return nil
	}

	out := *s
	out.RedisConfigs = maps.Clone(s.RedisConfigs)

	if s.Persistence != nil {
		p := *s.Persistence
		out.Persistence = &p
	}

	return &out
}

func versionAtLeast(version, floor string) bool {
	return slices.Index(redisVersions, version) >= slices.Index(redisVersions, floor)
}

// updatableFields are the fields instances.patch can change. The rest are
// immutable or changed through a custom method.
func updatableFields() []string {
	return []string{
		"displayName", "labels", "memorySizeGb", "redisConfigs", "replicaCount", "authEnabled", "maintenancePolicy",
		"readReplicasMode", "secondaryIpRange", "persistenceConfig", "maintenanceVersion",
	}
}

// CheckInstanceMask implements driver.RedisInstanceOps.
func (*Mock) CheckInstanceMask(_ context.Context, fields []string) error {
	if slices.Contains(fields, "redisVersion") {
		return errors.New(errors.InvalidArgument, "redisVersion cannot be changed with patch; use the upgrade method")
	}

	for _, f := range fields {
		if sub, ok := strings.CutPrefix(f, "persistenceConfig."); ok && persistenceSubfield(sub) {
			continue
		}

		if !slices.Contains(updatableFields(), f) {
			return errors.New(errors.InvalidArgument, "field "+f+" in updateMask cannot be updated")
		}
	}

	return nil
}

func persistenceSubfield(name string) bool {
	switch name {
	case "persistenceMode", "rdbSnapshotPeriod", "rdbSnapshotStartTime":
		return true
	}

	return false
}
