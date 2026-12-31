package driver

import (
	"context"
	"strings"
)

// ReplicationGroupSettingsChecker checks a settings change of a replication
// group without applying it.
type ReplicationGroupSettingsChecker interface {
	CheckReplicationGroupSettings(ctx context.Context, s ReplicationGroupSettings) error
}

// ElastiCacheParameterGroup is a cache parameter group: a named set of engine
// parameters of one family. Overrides holds only the parameters the user has
// changed from their default.
type ElastiCacheParameterGroup struct {
	Name        string
	Family      string
	Description string
	Overrides   map[string]string
}

// ElastiCacheParameter is one entry in a cache parameter group's
// parameter list, as returned by DescribeCacheParameters. Source is "system" for an
// engine-default value and "user" once the parameter has been modified via
// ModifyCacheParameterGroup.
type ElastiCacheParameter struct {
	Name                 string
	Value                string
	Source               string
	DataType             string
	AllowedValues        string
	IsModifiable         bool
	MinimumEngineVersion string
	Description          string
}

// ElastiCacheParameterUpdate is one name and value of a
// ModifyCacheParameterGroup or ResetCacheParameterGroup ParameterNameValues list. For a reset the Value is
// ignored. Only the Name identifies the parameter to restore to its default.
type ElastiCacheParameterUpdate struct {
	Name  string
	Value string
}

const (
	engineMemcached = "memcached"
	engineValkey    = "valkey"

	defaultGroupPrefix = "default."
	redisSplitMajor    = 6
)

// DefaultCacheFamily returns the parameter group family for an engine and version.
// Redis 6 uses "redis6.x", later Redis and Valkey use the major version, and
// older Redis and Memcached use major.minor.
func DefaultCacheFamily(engine, version string) string {
	engine = strings.ToLower(engine)
	parts := strings.Split(version, ".")
	major := parts[0]

	minor := "0"
	if len(parts) > 1 {
		minor = parts[1]
	}

	switch {
	case major == "":
		return engine
	case engine == engineMemcached:
		return engine + major + "." + minor
	case engine == engineValkey:
		return engine + major
	case major == "6":
		return engine + "6.x"
	case len(major) == 1 && major[0] < '0'+redisSplitMajor:
		return engine + major + "." + minor
	default:
		return engine + major
	}
}

// DefaultParameterGroupName is the name of the default group ElastiCache gives
// a cluster that didn't ask for one, such as "default.redis7".
func DefaultParameterGroupName(engine, version string) string {
	if engine == "" {
		return ""
	}

	return defaultGroupPrefix + DefaultCacheFamily(engine, version)
}

// CacheModifier is an OPTIONAL capability, discovered by type assertion: AWS
// ElastiCache changes a cluster in place.
type CacheModifier interface {
	ModifyCache(ctx context.Context, cfg ModifyCacheConfig) (*CacheInfo, error)
}

// CacheRebooter is an OPTIONAL capability, discovered by type assertion: AWS
// ElastiCache reboots the named nodes of a cluster, or all of them.
type CacheRebooter interface {
	RebootCache(ctx context.Context, name string, nodeIDs ...string) (*CacheInfo, error)
}

// ReplicationGroupParameterGroupModifier is an OPTIONAL capability, discovered
// by type assertion: it gives an AWS ElastiCache replication group another
// parameter group.
type ReplicationGroupParameterGroupModifier interface {
	ModifyReplicationGroupParameterGroup(ctx context.Context, id, name string) (*ReplicationGroup, error)
}

// ReplicationGroupDescriptionModifier is an OPTIONAL capability, discovered by
// type assertion: it changes the description of an AWS ElastiCache replication
// group.
type ReplicationGroupDescriptionModifier interface {
	ModifyReplicationGroupDescription(ctx context.Context, id, description string) (*ReplicationGroup, error)
}

// ReplicationGroupSettingsModifier is an OPTIONAL capability, discovered by
// type assertion: it changes the snapshot and log delivery settings of an AWS
// ElastiCache replication group.
type ReplicationGroupSettingsModifier interface {
	ModifyReplicationGroupSettings(
		ctx context.Context, id string, s ReplicationGroupSettings,
	) (*ReplicationGroup, error)
}

// ElastiCacheTagger is an OPTIONAL capability, discovered by type assertion:
// the tags of an AWS ElastiCache resource, by ARN.
type ElastiCacheTagger interface {
	AddTags(ctx context.Context, arn string, tags map[string]string) error
	ListTags(ctx context.Context, arn string) (map[string]string, error)
	RemoveTags(ctx context.Context, arn string, keys []string) error
}

// ElastiCacheParameterGroups is an OPTIONAL capability, discovered by type
// assertion: the parameter groups of AWS ElastiCache.
type ElastiCacheParameterGroups interface {
	CreateCacheParameterGroup(ctx context.Context, name, family, description string) (*ElastiCacheParameterGroup, error)
	DescribeCacheParameterGroups(ctx context.Context, names []string) ([]ElastiCacheParameterGroup, error)
	DescribeCacheParameters(ctx context.Context, name, source string) ([]ElastiCacheParameter, error)
	ModifyCacheParameterGroup(ctx context.Context, name string, updates []ElastiCacheParameterUpdate) error
	ResetCacheParameterGroup(ctx context.Context, name string, resetAll bool, names []string) error
	DeleteCacheParameterGroup(ctx context.Context, name string) error
}
