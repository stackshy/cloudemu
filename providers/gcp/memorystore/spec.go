package memorystore

import (
	"maps"
	"slices"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
)

const (
	minMemoryGB            = 1
	maxMemoryGB            = 300
	minReadReplicaMemoryGB = 5
	maxReadReplicas        = 5
	defaultReadReplicas    = 2
	minReadReplicaVersion  = "REDIS_5_0"

	readReplicasEnabled  = "READ_REPLICAS_ENABLED"
	readReplicasDisabled = "READ_REPLICAS_DISABLED"
)

// redisConfigSince maps each modifiable redisConfigs key to the first Redis
// version that accepts it. Empty means every supported version.
//
//nolint:gochecknoglobals // immutable lookup table
var redisConfigSince = map[string]string{
	"maxmemory-gb":             "",
	"maxmemory-policy":         "",
	"notify-keyspace-events":   "",
	"timeout":                  "",
	"databases":                "",
	"activedefrag":             "REDIS_4_0",
	"lfu-decay-time":           "REDIS_4_0",
	"lfu-log-factor":           "REDIS_4_0",
	"stream-node-max-bytes":    "REDIS_5_0",
	"stream-node-max-entries":  "REDIS_5_0",
	"lazyfree-lazy-eviction":   "REDIS_7_0",
	"lazyfree-lazy-expire":     "REDIS_7_0",
	"lazyfree-lazy-user-del":   "REDIS_7_0",
	"lazyfree-lazy-user-flush": "REDIS_7_0",
	"maxmemory-clients":        "REDIS_7_0",
}

func versionAtLeast(version, floor string) bool {
	return slices.Index(redisVersions, version) >= slices.Index(redisVersions, floor)
}

// resolveSpec checks a requested spec against the instance's tier and version
// and fills the defaults. old is the stored spec, nil on create.
func resolveSpec(req, old *driver.RedisSpec, tier, version string) (*driver.RedisSpec, error) {
	if req == nil {
		if old != nil {
			return cloneSpec(old), nil
		}

		req = &driver.RedisSpec{MemorySizeGB: minMemoryGB}
	}

	spec := cloneSpec(req)
	if spec.ReadReplicasMode == "" {
		spec.ReadReplicasMode = readReplicasDisabled
	}

	if spec.MemorySizeGB < minMemoryGB || spec.MemorySizeGB > maxMemoryGB {
		return nil, errors.Newf(errors.InvalidArgument,
			"memorySizeGb must be between %d and %d, got %d", minMemoryGB, maxMemoryGB, spec.MemorySizeGB)
	}

	if err := checkReadReplicas(spec, old, tier, version); err != nil {
		return nil, err
	}

	if err := resolveReplicaCount(spec, old == nil, tier); err != nil {
		return nil, err
	}

	if err := checkRedisConfigs(spec.RedisConfigs, version); err != nil {
		return nil, err
	}

	return spec, nil
}

func checkReadReplicas(spec, old *driver.RedisSpec, tier, version string) error {
	switch spec.ReadReplicasMode {
	case readReplicasDisabled:
		if old != nil && old.ReadReplicasMode == readReplicasEnabled {
			return errors.New(errors.InvalidArgument, "read replicas cannot be disabled once they are enabled")
		}

		return nil
	case readReplicasEnabled:
	default:
		return errors.Newf(errors.InvalidArgument, "invalid readReplicasMode %q", spec.ReadReplicasMode)
	}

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

// resolveReplicaCount applies the per-tier replicaCount rules. On create a zero
// count takes the default: 0 for BASIC, 1 for STANDARD_HA, 2 with read replicas.
func resolveReplicaCount(spec *driver.RedisSpec, create bool, tier string) error {
	want, lo, hi := 0, 0, 0

	switch {
	case tier == tierStandardHA && spec.ReadReplicasMode == readReplicasEnabled:
		want, lo, hi = defaultReadReplicas, 1, maxReadReplicas
	case tier == tierStandardHA:
		want, lo, hi = 1, 1, 1
	}

	if create && spec.ReplicaCount == 0 {
		spec.ReplicaCount = want
	}

	if spec.ReplicaCount < lo || spec.ReplicaCount > hi {
		return errors.Newf(errors.InvalidArgument,
			"replicaCount %d is out of range [%d-%d] for this instance", spec.ReplicaCount, lo, hi)
	}

	return nil
}

func checkRedisConfigs(cfg map[string]string, version string) error {
	for _, k := range slices.Sorted(maps.Keys(cfg)) {
		since, ok := redisConfigSince[k]
		if !ok {
			return errors.Newf(errors.InvalidArgument, "redisConfigs key %q is not supported", k)
		}

		if since != "" && !versionAtLeast(version, since) {
			return errors.Newf(errors.InvalidArgument, "redisConfigs key %q needs %s or later", k, since)
		}
	}

	return nil
}

func cloneSpec(s *driver.RedisSpec) *driver.RedisSpec {
	if s == nil {
		return nil
	}

	out := *s
	out.RedisConfigs = maps.Clone(s.RedisConfigs)

	return &out
}
