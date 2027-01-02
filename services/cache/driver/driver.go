// Package driver defines the interface for cache service implementations.
package driver

import (
	"context"
	"math"
	"time"

	"github.com/stackshy/cloudemu/v2/services/azureidentity"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Item represents a cached item.
type Item struct {
	Key       string
	Value     []byte
	TTL       time.Duration
	ExpiresAt time.Time
}

// CacheInfo describes a cache instance.
type CacheInfo struct {
	Name      string
	NodeType  string
	Engine    string
	Status    string
	Endpoint  string
	CreatedAt string
	Tags      map[string]string
	Scope     scope.Scope

	// AuthorizedNetwork and ConnectMode are the VPC network and the connect mode
	// of a GCP Memorystore instance, with their defaults; empty on other clouds.
	AuthorizedNetwork string
	ConnectMode       string

	// Location is the geo-region the cache was created in (Azure Redis
	// `location`, e.g. "westus2"). Empty for providers with no per-resource
	// region concept.
	Location string

	// PrimaryKey / SecondaryKey are the Azure Redis access keys clients use to
	// authenticate to the cache. Generated at create time by the Azure backend
	// and rotated by RegenerateCacheKey; empty for providers that do not model
	// access keys.
	PrimaryKey   string
	SecondaryKey string

	// ARN and EngineVersion are populated by the AWS ElastiCache backend (other
	// clouds leave them empty). The ARN is the tag-operation handle, so tag
	// read/write flows depend on it being set on Describe.
	ARN           string
	EngineVersion string

	// SKUFamily / SKUCapacity are the Azure Redis SKU family ("C" for
	// Basic/Standard, "P" for Premium) and capacity unit; empty/zero for
	// providers with no such concept. ShardCount and ReplicasPerPrimary model
	// a Premium clustered cache (both drive node-count cost); zero when
	// clustering is not configured.
	SKUFamily          string
	SKUCapacity        int
	ShardCount         int
	ReplicasPerPrimary int

	// NumCacheNodes / SubnetGroupName are populated by the AWS ElastiCache
	// backend. NumCacheNodes is the number of nodes in a Memcached cluster (1
	// for Redis); SubnetGroupName is the cache subnet group the cluster is
	// placed in, and deleting that group is refused while a cluster references
	// it. Both are empty/zero for non-AWS providers.
	NumCacheNodes   int
	SubnetGroupName string

	// CacheNodeIDs are a Memcached cluster's node ids once a resize has made
	// them other than "0001".."NNNN"; nil means that default numbering.
	// AWS-only.
	CacheNodeIDs []string

	// ReplicationGroupID is set on a cache cluster that is a member node of an
	// AWS ElastiCache replication group ("<groupId>-001", "<groupId>-002", …);
	// empty for a standalone cluster. Real ElastiCache exposes each member as a
	// describable single-node cache cluster carrying this back-reference, so IaC
	// that manages a replication group can read the members. AWS-only.
	ReplicationGroupID string

	// AutoMinorVersionUpgrade is the AWS ElastiCache flag controlling automatic
	// minor engine upgrades, echoed back on Describe. Real ElastiCache defaults
	// it to true, and terraform-provider-aws's schema default is also true, so
	// the backend must resolve and report it or the caller sees a perpetual diff
	// (config true vs. an absent/false read). AWS-only.
	AutoMinorVersionUpgrade bool

	// AtRestEncryptionEnabled, TransitEncryptionEnabled and AuthTokenEnabled
	// are the AWS ElastiCache encryption flags. A replication group member
	// reports its group's settings. AWS-only.
	AtRestEncryptionEnabled  bool
	TransitEncryptionEnabled bool
	AuthTokenEnabled         bool

	// ParameterGroupName is the custom AWS ElastiCache cache parameter group
	// attached to the cluster, echoed back on Describe so IaC that references a
	// custom group converges. Empty means the backend reports the engine's
	// default (default.<family>). AWS-only and left empty by other callers.
	ParameterGroupName string

	// RedisConfiguration mirrors the Azure Redis `redisConfiguration` map
	// (maxmemory-policy, maxmemory-reserved, and unmodeled passthrough keys),
	// echoed back verbatim so azurerm_redis_cache converges. Nil for providers
	// that do not model it.
	RedisConfiguration map[string]string

	// EnableNonSSLPort mirrors the Azure Redis `enableNonSslPort` flag. A pointer
	// so a partial (tags/scale-only) update that omits it leaves the stored value
	// unchanged. Nil for providers that do not model it.
	EnableNonSSLPort *bool

	// MinimumTLSVersion / PublicNetworkAccess mirror the Azure Redis
	// `minimumTlsVersion` ("1.0"/"1.1"/"1.2") and `publicNetworkAccess`
	// ("Enabled"/"Disabled") fields. Empty for providers that do not model them.
	MinimumTLSVersion   string
	PublicNetworkAccess string

	// RedisVersion is the Azure Redis engine version the cache was created with
	// (`redisVersion`), echoed back instead of a hardcoded default. Empty for
	// providers that do not model it.
	RedisVersion string

	// Zones and Identity are the availability zones and managed identity of an
	// Azure Redis cache. Empty for providers that do not model them.
	Zones    []string                `json:",omitempty"`
	Identity *azureidentity.Identity `json:",omitempty"`

	// SecurityGroupIDs, SnapshotRetentionLimit, SnapshotWindow and
	// PreferredMaintenanceWindow are the AWS ElastiCache cluster settings echoed
	// on Describe so IaC converges after apply. A replication group member
	// reports its group's snapshot settings. AWS-only.
	SecurityGroupIDs           []string
	SnapshotRetentionLimit     int
	SnapshotWindow             string
	PreferredMaintenanceWindow string

	// FailedOver is set on a GCP Memorystore STANDARD_HA instance whose primary
	// currently runs in the alternative zone after a failover. GCP-only.
	FailedOver bool

	// MaintenancePolicy is the GCP Memorystore maintenance window, nil when
	// none is set. GCP-only.
	MaintenancePolicy *RedisMaintenancePolicy

	// Redis is the GCP Memorystore sizing and replica settings, nil for other
	// clouds. GCP-only.
	Redis *RedisSpec

	// ServerCACerts are the CA certificates of a GCP Memorystore instance with
	// in-transit encryption, empty without it. GCP-only.
	ServerCACerts []RedisServerCA
}

// CacheConfig describes a cache instance to create.
type CacheConfig struct {
	Name     string
	NodeType string
	// SKUName is the Azure pricing tier (Basic, Standard, Premium). With
	// SKUFamily and SKUCapacity it gives the NodeType when that is empty.
	SKUName       string
	Engine        string // "redis", "memcached"
	EngineVersion string
	AuthToken     string // AWS ElastiCache AUTH token, empty for none
	Tags          map[string]string

	// Location is the geo-region the cache is created in (Azure Redis
	// `location`). Optional and left empty by non-Azure callers.
	Location string

	// Scope records where the resource lives (Azure subscription/resource
	// group, GCP project). Zero for AWS and unscoped portable callers.
	Scope scope.Scope

	// SKUFamily / SKUCapacity carry the Azure Redis SKU family ("C"/"P") and
	// capacity unit. ShardCount / ReplicasPerPrimary configure a Premium
	// clustered cache. All are optional and left zero by non-Azure callers.
	SKUFamily          string
	SKUCapacity        int
	ShardCount         int
	ReplicasPerPrimary int

	// NumCacheNodes is the requested node count for an AWS Memcached cluster
	// (1-40); zero means unspecified and the backend defaults it to 1.
	// SubnetGroupName names the cache subnet group the cluster is placed in.
	// Both are AWS-only and left zero/empty by other callers.
	NumCacheNodes   int
	SubnetGroupName string

	// Port is the requested TCP port the AWS ElastiCache cluster listens on;
	// zero means unspecified and the backend defaults it per engine (Redis
	// 6379, Memcached 11211). AWS-only and left zero by other callers.
	Port int

	// AutoMinorVersionUpgrade requests the AWS ElastiCache automatic-minor-upgrade
	// flag. A pointer so an omitted parameter (nil) can be defaulted to the real
	// ElastiCache default (true) rather than coerced to false. AWS-only and left
	// nil by other callers.
	AutoMinorVersionUpgrade *bool

	// ParameterGroupName names a custom AWS ElastiCache cache parameter group
	// to attach; empty means the backend reports the engine's default
	// (default.<family>). AWS-only and left empty by other callers.
	ParameterGroupName string

	// RedisConfiguration carries the Azure Redis `redisConfiguration` map
	// (maxmemory-policy, maxmemory-reserved, and unmodeled passthrough keys). On
	// UpdateCache, nil means "not supplied" and leaves the stored value
	// unchanged. Nil for non-Azure callers.
	RedisConfiguration map[string]string

	// EnableNonSSLPort carries the Azure Redis `enableNonSslPort` flag. A pointer
	// so a partial update that omits it (nil) leaves the stored value unchanged.
	// Nil for non-Azure callers.
	EnableNonSSLPort *bool

	// MinimumTLSVersion / PublicNetworkAccess carry the Azure Redis
	// `minimumTlsVersion` and `publicNetworkAccess` fields. On UpdateCache, empty
	// leaves the stored value unchanged. Empty for non-Azure callers.
	MinimumTLSVersion   string
	PublicNetworkAccess string

	// RedisVersion is the requested Azure Redis engine version (`redisVersion`);
	// empty defaults to the backend's default. Empty for non-Azure callers.
	RedisVersion string

	// Zones and Identity are the availability zones and managed identity of an
	// Azure Redis cache. On UpdateCache, nil leaves the stored value unchanged
	// and an identity of type None removes it. Nil for non-Azure callers.
	Zones    []string
	Identity *azureidentity.Identity

	// SnapshotName restores the new cache cluster from an existing ElastiCache
	// snapshot: the cluster's engine, engine version, node type, node count, and
	// port are seeded from the snapshot for any field the request leaves unset.
	// SnapshotArns names S3 RDB objects to seed a restore from an external backup;
	// the in-memory backend accepts them but does not read S3 data. Both are
	// AWS-only and left empty by other callers.
	SnapshotName string
	SnapshotArns []string

	// SecurityGroupIDs are the VPC security groups attached to the cluster.
	// SnapshotRetentionLimit (0-35 days) and SnapshotWindow (hh24:mi-hh24:mi)
	// configure automatic backups and are Redis/Valkey only.
	// PreferredMaintenanceWindow is ddd:hh24:mi-ddd:hh24:mi; empty lets the
	// backend assign one. All are AWS-only and left empty by other callers.
	SecurityGroupIDs           []string
	SnapshotRetentionLimit     int
	SnapshotWindow             string
	PreferredMaintenanceWindow string

	// AuthEnabled turns GCP Memorystore AUTH on or off; nil leaves it unchanged.
	// GCP-only.
	AuthEnabled *bool

	// MaintenancePolicy sets the GCP Memorystore maintenance policy; nil leaves
	// it unchanged and an empty value removes it. GCP-only.
	MaintenancePolicy *RedisMaintenancePolicy

	// Redis sets GCP Memorystore instance settings. On update it is the
	// whole desired value. Nil leaves the stored value unchanged.
	Redis *RedisSpec

	// RequireRedisTier makes GCP Memorystore creates require NodeType.
	// Otherwise an empty NodeType defaults to BASIC.
	RequireRedisTier bool
}

// ModifyCacheConfig carries the mutable fields of an AWS ElastiCache
// ModifyCacheCluster call. It is an AWS-only surface (not part of the portable
// Cache interface); the wire handler type-asserts for a modifier that accepts
// it. Empty/zero fields leave the corresponding attribute unchanged.
type ModifyCacheConfig struct {
	Name          string
	NodeType      string
	EngineVersion string

	// NumCacheNodes rescales a Memcached cluster; zero leaves the node count
	// unchanged. The backend re-validates it against the cluster's engine.
	NumCacheNodes int

	// CacheNodeIDsToRemove names the nodes a Memcached scale-down removes
	// (CacheNodeIdsToRemove); empty removes the highest-numbered ones.
	CacheNodeIDsToRemove []string

	// AutoMinorVersionUpgrade updates the automatic-minor-upgrade flag; nil
	// leaves the stored value unchanged.
	AutoMinorVersionUpgrade *bool

	// SecurityGroupIDs, when non-empty, replaces the attached security groups.
	// The other three are nil to leave the stored value unchanged.
	SecurityGroupIDs           []string
	SnapshotRetentionLimit     *int
	SnapshotWindow             *string
	PreferredMaintenanceWindow *string
}

// Cache is the interface that cache provider implementations must satisfy.
//
//cloudemu:primary
type Cache interface {
	CreateCache(ctx context.Context, config CacheConfig) (*CacheInfo, error)

	// UpdateCache replaces the mutable fields (node type, tags) of an
	// existing cache, mirroring ARM CreateOrUpdate-on-existing.
	UpdateCache(ctx context.Context, config CacheConfig) (*CacheInfo, error)
	DeleteCache(ctx context.Context, name string) error
	GetCache(ctx context.Context, name string) (*CacheInfo, error)
	ListCaches(ctx context.Context, filter scope.Scope) ([]CacheInfo, error)

	Set(ctx context.Context, cacheName, key string, value []byte, ttl time.Duration) error
	Get(ctx context.Context, cacheName, key string) (*Item, error)
	Delete(ctx context.Context, cacheName, key string) error
	Keys(ctx context.Context, cacheName, pattern string) ([]string, error)
	FlushAll(ctx context.Context, cacheName string) error

	// TTL management
	Expire(ctx context.Context, cacheName, key string, ttl time.Duration) error
	GetTTL(ctx context.Context, cacheName, key string) (time.Duration, error)
	Persist(ctx context.Context, cacheName, key string) error

	// Atomic counters
	Incr(ctx context.Context, cacheName, key string) (int64, error)
	IncrBy(ctx context.Context, cacheName, key string, delta int64) (int64, error)
	Decr(ctx context.Context, cacheName, key string) (int64, error)
	DecrBy(ctx context.Context, cacheName, key string, delta int64) (int64, error)
}

// SubnetGroup is a named set of subnets an ElastiCache cluster is placed into.
type SubnetGroup struct {
	Name        string
	Description string
	VPCID       string
	SubnetIDs   []string
	Status      string
	ARN         string
}

// SubnetGroupConfig describes a cache subnet group to create.
type SubnetGroupConfig struct {
	Name        string
	Description string
	SubnetIDs   []string
}

// SubnetGroups is an OPTIONAL capability, discovered by type assertion. Cache
// subnet groups are an AWS concept; drivers for other clouds do not model them
// and answering InvalidAction is the truthful response there.
type SubnetGroups interface {
	CreateCacheSubnetGroup(ctx context.Context, cfg SubnetGroupConfig) (*SubnetGroup, error)
	DescribeCacheSubnetGroups(ctx context.Context, names []string) ([]SubnetGroup, error)
	DeleteCacheSubnetGroup(ctx context.Context, name string) error
	// ModifyCacheSubnetGroup replaces the group's subnets and description. An
	// empty SubnetIDs or Description leaves that field unchanged.
	ModifyCacheSubnetGroup(ctx context.Context, cfg SubnetGroupConfig) (*SubnetGroup, error)
}

// ReplicationGroup is a primary cache node plus its replicas, addressed
// through a single primary endpoint.
type ReplicationGroup struct {
	ID              string
	Description     string
	Status          string
	Engine          string
	EngineVersion   string
	NodeType        string
	NumCacheNodes   int
	PrimaryAddress  string
	PrimaryPort     int
	SubnetGroupName string
	ARN             string

	// ParameterGroupName is the cache parameter group the group's nodes use.
	// Empty means the engine default. AWS-only.
	ParameterGroupName string

	// ReaderAddress / ReaderPort are the read-only endpoint clients use to scale
	// reads across the group's replicas. AWS-only; empty for other clouds.
	ReaderAddress string
	ReaderPort    int

	// MemberClusters is the set of cache cluster ids that make up the group
	// (`<id>-001`, `<id>-002`, …), read by IaC to enumerate the group's nodes.
	MemberClusters []string

	// AutomaticFailover is the failover status ("enabled" / "disabled") IaC
	// reads back to confirm the requested setting took effect.
	AutomaticFailover string

	// Encryption, backup and log delivery settings, echoed on Describe so IaC
	// sees what it requested. AWS-only.
	AtRestEncryptionEnabled   bool
	TransitEncryptionEnabled  bool
	AuthTokenEnabled          bool
	AuthToken                 string // what a real engine asks clients for; no response carries it
	KmsKeyID                  string
	SnapshotRetentionLimit    int
	SnapshotWindow            string
	LogDeliveryConfigurations []LogDeliveryConfiguration

	// SecurityGroupIDs are the VPC security groups attached to the group; its
	// member clusters report them as active SecurityGroups. AWS-only.
	SecurityGroupIDs []string

	// ClusterMode is "enabled", "disabled" or "compatible"; ClusterEnabled is
	// true for cluster mode enabled. NodeGroups are the shards (one for cluster
	// mode disabled). ConfigurationAddress/Port is the cluster-mode-enabled
	// configuration endpoint. MultiAZ is "enabled"/"disabled". UserGroupIDs are
	// the associated RBAC user groups. AWS-only.
	ClusterMode          string
	ClusterEnabled       bool
	NodeGroups           []NodeGroup
	ConfigurationAddress string
	ConfigurationPort    int
	MultiAZ              string
	UserGroupIDs         []string
}

// LogDeliveryConfiguration is one engine log stream (slow-log or engine-log) a
// replication group delivers to CloudWatch Logs or Kinesis Data Firehose.
// Destination is the log group or delivery stream name. AWS-only.
type LogDeliveryConfiguration struct {
	LogType         string
	DestinationType string
	Destination     string
	LogFormat       string
	Status          string
}

// LogDeliveryRequest adds or replaces (Enabled) or removes (!Enabled) the log
// delivery for one LogType.
type LogDeliveryRequest struct {
	LogDeliveryConfiguration
	Enabled bool
}

// ReplicationGroupSettings is a ModifyReplicationGroup change to the backup and
// log delivery settings. A nil field is left unchanged. AWS-only.
type ReplicationGroupSettings struct {
	SnapshotRetentionLimit *int
	SnapshotWindow         *string
	LogDelivery            []LogDeliveryRequest

	// SecurityGroupIDs, when non-empty, replaces the group's security groups.
	SecurityGroupIDs []string

	// AuthToken changes the AUTH token as AuthTokenUpdateStrategy says: ROTATE
	// (the default) and SET replace it, DELETE removes it. Nil leaves it.
	AuthToken               *string
	AuthTokenUpdateStrategy string
}

// ReplicationGroupConfig describes a replication group to create.
type ReplicationGroupConfig struct {
	ID               string
	Description      string
	Engine           string
	EngineVersion    string
	NodeType         string
	NumCacheNodes    int
	SubnetGroupName  string
	SecurityGroupIDs []string

	// ParameterGroupName names an existing cache parameter group. Empty means
	// the engine default. AWS-only.
	ParameterGroupName string

	// AutomaticFailoverEnabled requests automatic failover for the group,
	// reflected as AutomaticFailover ("enabled"/"disabled") on Describe.
	AutomaticFailoverEnabled bool

	// Encryption, backup and log delivery settings. A given AuthToken implies
	// AuthTokenEnabled. AWS-only.
	AtRestEncryptionEnabled  bool
	TransitEncryptionEnabled bool
	AuthTokenEnabled         bool
	AuthToken                string
	KmsKeyID                 string
	SnapshotRetentionLimit   int
	SnapshotWindow           string
	LogDelivery              []LogDeliveryRequest

	// SnapshotName restores the new replication group from an existing
	// ElastiCache snapshot: the group's engine, engine version, node type, and
	// node count are seeded from the snapshot for any field the request leaves
	// unset. SnapshotArns names S3 RDB objects to seed from an external backup;
	// accepted but not read. Both are AWS-only and left empty by other callers.
	SnapshotName string
	SnapshotArns []string

	// NumNodeGroups, ReplicasPerNodeGroup and NodeGroups describe a cluster-mode
	// enabled group's shards. ReplicasPerNodeGroup is nil when unset. ClusterMode
	// is the requested mode ("" when omitted). MultiAZEnabled and UserGroupIDs
	// are the Multi-AZ flag and RBAC user groups. AWS-only.
	NumNodeGroups        int
	ReplicasPerNodeGroup *int
	NodeGroups           []NodeGroupConfig
	ClusterMode          string
	MultiAZEnabled       bool
	UserGroupIDs         []string

	// Tags are the group's create-time tags, read back through ListTags.
	// AWS-only.
	Tags map[string]string
}

// DeleteReplicationGroupOptions carries the optional delete-time behaviors of
// ElastiCache DeleteReplicationGroup. FinalSnapshotIdentifier, when set, takes a
// final snapshot of the group before it is removed; RetainPrimaryCluster, when
// set, keeps the primary node group as a standalone cache cluster instead of
// deleting it.
type DeleteReplicationGroupOptions struct {
	RetainPrimaryCluster    bool
	FinalSnapshotIdentifier string
}

// ReplicationGroups is an OPTIONAL capability, discovered by type assertion.
// Replication groups are an AWS ElastiCache concept; drivers for other clouds
// do not model them.
type ReplicationGroups interface {
	CreateReplicationGroup(ctx context.Context, cfg ReplicationGroupConfig) (*ReplicationGroup, error)
	DescribeReplicationGroups(ctx context.Context, ids []string) ([]ReplicationGroup, error)
	ModifyReplicationGroup(ctx context.Context, id string, numCacheNodes int) (*ReplicationGroup, error)
	DeleteReplicationGroup(ctx context.Context, id string, opts DeleteReplicationGroupOptions) error
}

// Snapshot is a point-in-time backup of an ElastiCache cluster or replication
// group. It captures the source's engine/node identity so a restore can
// recreate a like-for-like cluster.
type Snapshot struct {
	Name               string
	CacheClusterID     string
	ReplicationGroupID string
	Status             string
	Source             string
	Engine             string
	EngineVersion      string
	NodeType           string
	NumCacheNodes      int
	Port               int
	ParameterGroupName string
	SnapshotWindow     string
	RetentionLimit     int
	ARN                string
	CreatedAt          time.Time
}

// SnapshotConfig describes a snapshot to create. Exactly one of CacheClusterID
// or ReplicationGroupID identifies the source.
type SnapshotConfig struct {
	SnapshotName       string
	CacheClusterID     string
	ReplicationGroupID string
	KmsKeyID           string
	Tags               map[string]string
}

// SnapshotFilter narrows a DescribeSnapshots call. Empty fields do not filter.
type SnapshotFilter struct {
	SnapshotName       string
	CacheClusterID     string
	ReplicationGroupID string
}

// CopySnapshotConfig describes a CopySnapshot request: SourceSnapshotName names
// the existing snapshot to copy, TargetSnapshotName the new snapshot to create.
// TargetBucket (an S3 export bucket) and KmsKeyID are accepted for wire fidelity;
// the in-memory backend records neither S3 objects nor KMS keys.
type CopySnapshotConfig struct {
	SourceSnapshotName string
	TargetSnapshotName string
	TargetBucket       string
	KmsKeyID           string
	Tags               map[string]string
}

// Snapshots is an OPTIONAL capability, discovered by type assertion.
// ElastiCache snapshots are an AWS concept (Redis/Valkey only); drivers for other
// clouds do not model them and answering InvalidAction is the truthful response.
type Snapshots interface {
	CreateSnapshot(ctx context.Context, cfg SnapshotConfig) (*Snapshot, error)
	DescribeSnapshots(ctx context.Context, filter SnapshotFilter) ([]Snapshot, error)

	// CopySnapshot deep-copies an existing snapshot to a new name, so mutating
	// either the source or the copy leaves the other untouched. A missing source
	// reports SnapshotNotFoundFault; an existing target reports
	// SnapshotAlreadyExistsFault.
	CopySnapshot(ctx context.Context, cfg CopySnapshotConfig) (*Snapshot, error)

	// DeleteSnapshot removes a snapshot and returns its last state (marked
	// "deleting"). A missing snapshot reports SnapshotNotFoundFault.
	DeleteSnapshot(ctx context.Context, name string) (*Snapshot, error)
}

// AccessKeys is an OPTIONAL capability, discovered by type assertion. Azure
// Cache for Redis exposes the cache's two access keys via listKeys and rotates
// them via regenerateKey; no other cloud in this emulator models cache access
// keys, so their drivers do not implement this interface.
type AccessKeys interface {
	// ListCacheKeys returns the cache's current primary and secondary access
	// keys.
	ListCacheKeys(ctx context.Context, name string) (primary, secondary string, err error)

	// RegenerateCacheKey rotates the requested key ("Primary" or "Secondary")
	// and returns both current keys.
	RegenerateCacheKey(ctx context.Context, name, keyType string) (primary, secondary string, err error)
}

// PatchScheduleEntry is one weekly maintenance window of an Azure Cache for
// Redis patch schedule.
type PatchScheduleEntry struct {
	DayOfWeek         string // Monday..Sunday, Everyday or Weekend
	StartHourUTC      int    // 0-23
	MaintenanceWindow string // ISO 8601 duration, PT5H when unset
}

// FirewallRule is an Azure Cache for Redis IPv4 firewall rule.
type FirewallRule struct {
	Name    string
	StartIP string
	EndIP   string
}

// RedisInstances is the optional ARM view of Azure Cache for Redis: a cache is
// addressed by its resource group and name.
type RedisInstances interface {
	// GetCacheInScope returns the cache when it lives in the resource group.
	GetCacheInScope(ctx context.Context, name string, in scope.Scope) (*CacheInfo, error)
	// ParentCache is GetCacheInScope for a request about a child of the cache.
	ParentCache(ctx context.Context, name string, in scope.Scope) (*CacheInfo, error)
	// UpdateCacheInScope updates the cache when it lives in cfg.Scope, merging
	// the fields cfg supplies (the PATCH path).
	UpdateCacheInScope(ctx context.Context, cfg CacheConfig) (*CacheInfo, error)
	// ReplaceCacheInScope replaces the cache's mutable state with cfg when the
	// cache lives in cfg.Scope: an ARM PUT carries the whole desired state, so a
	// setting the request omits goes back to its create-time default.
	ReplaceCacheInScope(ctx context.Context, cfg CacheConfig) (*CacheInfo, error)
	// CheckKeyRequest refuses a key rotation of an unknown key, or of a cache
	// outside the resource group.
	CheckKeyRequest(ctx context.Context, name string, in scope.Scope, keyType string) error
	// ForceRebootCache reboots nodes of a cache of the resource group, which
	// can lose its data. shardID picks a shard of a clustered cache.
	ForceRebootCache(ctx context.Context, name string, in scope.Scope, rebootType string, shardID *int) error
}

// NoStartHour is the StartHourUTC of an entry whose request named no hour.
const NoStartHour = math.MinInt

// RedisChildren is an OPTIONAL capability, discovered by type assertion. Azure
// Cache for Redis keeps a patch schedule and firewall rules per cache; no other
// cloud in this emulator models them. Every method reports NotFound when the
// cache is missing, and the child state is removed with the cache.
type RedisChildren interface {
	// SetPatchSchedule replaces the cache's patch schedule. created is true
	// when the cache had none. Invalid entries report InvalidArgument.
	SetPatchSchedule(ctx context.Context, cache string, entries []PatchScheduleEntry) (created bool, err error)

	// GetPatchSchedule returns the patch schedule, NotFound when none is set.
	GetPatchSchedule(ctx context.Context, cache string) ([]PatchScheduleEntry, error)

	// DeletePatchSchedule removes the patch schedule and reports whether one
	// existed.
	DeletePatchSchedule(ctx context.Context, cache string) (existed bool, err error)

	// PutFirewallRule creates or replaces a rule. created is true for a new
	// rule. A non-IPv4 address or start above end reports InvalidArgument.
	PutFirewallRule(ctx context.Context, cache string, rule FirewallRule) (created bool, err error)

	// GetFirewallRule returns a rule, NotFound when it does not exist.
	GetFirewallRule(ctx context.Context, cache, name string) (FirewallRule, error)

	// DeleteFirewallRule removes a rule and reports whether it existed.
	DeleteFirewallRule(ctx context.Context, cache, name string) (existed bool, err error)

	// ListFirewallRules returns the cache's rules sorted by name.
	ListFirewallRules(ctx context.Context, cache string) ([]FirewallRule, error)
}
