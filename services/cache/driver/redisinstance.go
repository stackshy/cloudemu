package driver

import "context"

// RedisSpec is the sizing and replica part of a GCP Memorystore for Redis
// instance.
type RedisSpec struct {
	MemorySizeGB int

	// ReplicaCount is the number of replica nodes. Zero on create means the
	// tier default.
	ReplicaCount int

	// ReadReplicasMode is READ_REPLICAS_DISABLED or READ_REPLICAS_ENABLED; empty
	// means disabled.
	ReadReplicasMode string

	RedisConfigs map[string]string

	// SecondaryIPRange is the extra range read replicas are placed in: "auto",
	// a CIDR or an allocated range name.
	SecondaryIPRange string

	// Persistence is the RDB snapshot setting; nil means disabled.
	Persistence *RedisPersistence

	// ReservedIPRange is the range the instance's addresses come from: a CIDR, or
	// with PRIVATE_SERVICE_ACCESS the name of an allocated range. The backend
	// picks a free block when it is empty. Fixed at create.
	ReservedIPRange string

	// AuthorizedNetwork is the VPC network the instance is attached to, as a name
	// or a resource path; empty means "default". Fixed at create.
	AuthorizedNetwork string

	// ConnectMode is DIRECT_PEERING or PRIVATE_SERVICE_ACCESS; empty means
	// DIRECT_PEERING. Fixed at create.
	ConnectMode string

	// TransitEncryptionMode is SERVER_AUTHENTICATION for an instance that serves
	// TLS; DISABLED or empty means it does not. Fixed at create.
	TransitEncryptionMode string

	// CustomerManagedKey is the KMS key that encrypts the instance at rest, empty
	// with a Google managed key. Fixed at create.
	CustomerManagedKey string
}

// RedisServerCA is a CA certificate that signs the server certificate of a GCP
// Memorystore for Redis instance with in-transit encryption.
type RedisServerCA struct {
	SerialNumber    string
	Cert            string // PEM
	CreateTime      string // RFC 3339
	ExpireTime      string // RFC 3339
	SHA1Fingerprint string
}

// RedisPersistence is a GCP Memorystore for Redis persistence config.
type RedisPersistence struct {
	Mode           string // "DISABLED" or "RDB"
	SnapshotPeriod string // "ONE_HOUR" through "TWENTY_FOUR_HOURS", RDB only
	// SnapshotStartTime is RFC 3339, RDB only. The backend sets it when empty.
	SnapshotStartTime string
}

// RedisMaintenancePolicy is a GCP Memorystore for Redis maintenance policy.
type RedisMaintenancePolicy struct {
	Description   string
	WeeklyWindows []RedisMaintenanceWindow

	// CreateTime and UpdateTime are set by the backend.
	CreateTime string
	UpdateTime string
}

// RedisMaintenanceWindow is one weekly maintenance window, starting at a UTC
// time of day.
type RedisMaintenanceWindow struct {
	Day     string // "MONDAY" through "SUNDAY"
	Hours   int
	Minutes int
	Seconds int
	Nanos   int
}

// RedisInstanceOps is an OPTIONAL capability, discovered by type assertion, for
// the GCP Memorystore for Redis instance verbs that the portable Cache interface
// does not cover. Other clouds do not implement it.
type RedisInstanceOps interface {
	// CheckInstanceMask checks the fields an update of an instance names.
	CheckInstanceMask(ctx context.Context, fields []string) error

	// UpgradeRedisVersion moves an instance to a newer Redis version. A version
	// that is unknown or not newer than the current one reports InvalidArgument.
	UpgradeRedisVersion(ctx context.Context, name, version string) (*CacheInfo, error)

	// FailoverCache swaps the primary of a STANDARD_HA instance. An empty
	// dataProtectionMode means LIMITED_DATA_LOSS.
	FailoverCache(ctx context.Context, name, dataProtectionMode string) (*CacheInfo, error)

	// ExportCache writes the instance data to a gs://bucket/object URI.
	ExportCache(ctx context.Context, name, uri string) (*CacheInfo, error)

	// ImportCache replaces the instance data with the gs://bucket/object file.
	ImportCache(ctx context.Context, name, uri string) (*CacheInfo, error)

	// RescheduleMaintenance moves the instance's pending maintenance. scheduleTime
	// is RFC 3339 and only used with SPECIFIC_TIME.
	RescheduleMaintenance(ctx context.Context, name, rescheduleType, scheduleTime string) (*CacheInfo, error)

	// AuthString returns the AUTH string, empty when AUTH is disabled.
	AuthString(ctx context.Context, name string) (string, error)
}

// RedisLocation is a region Memorystore for Redis is offered in.
type RedisLocation struct {
	ID    string
	Zones []string
}

// RedisLocations is an OPTIONAL capability, discovered by type assertion, for
// the locations of GCP Memorystore for Redis. Other clouds do not implement it.
type RedisLocations interface {
	// ListRedisLocations returns the locations, ordered by id.
	ListRedisLocations(ctx context.Context) ([]RedisLocation, error)

	// GetRedisLocation returns the location named id, or NotFound.
	GetRedisLocation(ctx context.Context, id string) (*RedisLocation, error)
}
