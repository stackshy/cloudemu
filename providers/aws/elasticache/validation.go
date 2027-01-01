package elasticache

import (
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

const (
	engineRedis  = "redis"
	engineValkey = "valkey"

	defaultGroupPrefix  = "default."
	clusterOnSuffix     = ".cluster.on"
	redisSplitMajor     = 6
	maxReplicationNodes = 6
)

// knownFamilies lists the parameter group families real ElastiCache ships a
// default group for.
func knownFamilies() []string {
	return []string{
		"memcached1.4", "memcached1.5", "memcached1.6",
		"redis2.6", "redis2.8", "redis3.2", "redis4.0", "redis5.0", "redis6.x", "redis7",
		"valkey7", "valkey8",
	}
}

// validateEngine checks the engine against the ones ElastiCache supports.
// A replication group can't use memcached.
func validateEngine(engine string, replicationGroup bool) error {
	switch strings.ToLower(engine) {
	case engineRedis, engineValkey:
		return nil
	case engineMemcached:
		if !replicationGroup {
			return nil
		}
	}

	return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for Engine: %s", engine)
}

// defaultGroupFamily reports whether name is a built-in default group and
// returns its family. "default.redis7.cluster.on" maps to "redis7".
func defaultGroupFamily(name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, defaultGroupPrefix)
	if !ok {
		return "", false
	}

	family, clusterOn := strings.CutSuffix(rest, clusterOnSuffix)

	for _, f := range knownFamilies() {
		if family == f && (!clusterOn || hasClusterOnDefault(f)) {
			return f, true
		}
	}

	return "", false
}

// hasClusterOnDefault reports whether a family also ships a
// "default.<family>.cluster.on" group. Memcached and Redis before 3.2 don't.
func hasClusterOnDefault(family string) bool {
	return !strings.HasPrefix(family, engineMemcached) && family != "redis2.6" && family != "redis2.8"
}

// defaultGroupNames lists every built-in default parameter group name.
func defaultGroupNames() []string {
	var out []string

	for _, f := range knownFamilies() {
		out = append(out, defaultGroupPrefix+f)
		if hasClusterOnDefault(f) {
			out = append(out, defaultGroupPrefix+f+clusterOnSuffix)
		}
	}

	return out
}

// lookupParameterGroup returns a stored group, or the built-in default group
// when name is one.
func (m *Mock) lookupParameterGroup(name string) (cachedriver.ElastiCacheParameterGroup, bool) {
	if pg, ok := m.parameterGroups.Get(name); ok {
		return pg, true
	}

	family, ok := defaultGroupFamily(name)
	if !ok {
		return cachedriver.ElastiCacheParameterGroup{}, false
	}

	return cachedriver.ElastiCacheParameterGroup{Name: name, Family: family, Description: "Default parameter group for " + family}, true
}

// requireParameterGroup rejects a create that names a parameter group that
// doesn't exist. An empty name means the engine default.
func (m *Mock) requireParameterGroup(name string) error {
	if name == "" {
		return nil
	}

	if _, ok := m.lookupParameterGroup(name); !ok {
		return parameterGroupNotFound(name)
	}

	return nil
}

// rejectDefaultGroupChange refuses to change or delete a built-in default group.
func rejectDefaultGroupChange(name string) error {
	if _, ok := defaultGroupFamily(name); ok {
		return cerrors.Newf(cerrors.InvalidArgument, "default cache parameter group %q can't be modified or deleted", name)
	}

	return nil
}

// validateReplicationNodeCount checks NumCacheClusters. A replication group has
// a primary and at most 5 replicas. Zero means unset and is defaulted.
func validateReplicationNodeCount(n int) error {
	if n < 0 || n > maxReplicationNodes {
		return cerrors.Newf(cerrors.InvalidArgument,
			"NumCacheClusters must be between 1 and %d", maxReplicationNodes)
	}

	return nil
}
