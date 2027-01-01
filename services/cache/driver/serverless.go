package driver

import (
	"context"
	"time"
)

// UsageLimit is a Minimum/Maximum pair; zero means unset.
type UsageLimit struct {
	Minimum int
	Maximum int
}

// CacheUsageLimits bounds a serverless cache. Storage is in GB, ECPU is
// ElastiCache Processing Units per second. A nil pointer means unset.
type CacheUsageLimits struct {
	DataStorage *UsageLimit
	ECPU        *UsageLimit
}

// ServerlessCache is an ElastiCache Serverless cache. AWS-only.
type ServerlessCache struct {
	Name                  string
	ARN                   string
	Description           string
	Status                string
	CreatedAt             time.Time
	Engine                string
	MajorEngineVersion    string
	FullEngineVersion     string
	ConnectionType        string
	NetworkType           string
	StorageEncryptionType string
	KmsKeyID              string
	UsageLimits           *CacheUsageLimits
	EndpointAddress       string
	EndpointPort          int
	ReaderAddress         string
	ReaderPort            int
	SubnetIDs             []string
	SecurityGroupIDs      []string
	SnapshotRetention     int
	DailySnapshotTime     string
	UserGroupID           string
}

// ServerlessCacheConfig is a CreateServerlessCache request.
type ServerlessCacheConfig struct {
	Name               string
	Description        string
	Engine             string
	MajorEngineVersion string
	ConnectionType     string
	NetworkType        string
	KmsKeyID           string
	UsageLimits        *CacheUsageLimits
	SubnetIDs          []string
	SecurityGroupIDs   []string
	SnapshotRetention  *int
	DailySnapshotTime  string
	UserGroupID        string
	Tags               map[string]string
}

// ServerlessCacheChange is a ModifyServerlessCache request; nil fields stay.
type ServerlessCacheChange struct {
	Name               string
	Description        *string
	Engine             string
	MajorEngineVersion string
	UsageLimits        *CacheUsageLimits
	SecurityGroupIDs   []string
	SnapshotRetention  *int
	DailySnapshotTime  *string
	UserGroupID        string
	RemoveUserGroup    bool
}

// ServerlessCacheSnapshot is a backup of a serverless cache. AWS-only.
type ServerlessCacheSnapshot struct {
	Name           string
	ARN            string
	SnapshotType   string
	Status         string
	BytesUsed      string
	CreatedAt      time.Time
	KmsKeyID       string
	CacheName      string
	Engine         string
	MajorVersion   string
	ExportedBucket string
}

// ServerlessCaches is an OPTIONAL AWS-only capability, discovered by type assertion, for serverless caches.
type ServerlessCaches interface {
	CreateServerlessCache(ctx context.Context, cfg *ServerlessCacheConfig) (*ServerlessCache, error)
	DescribeServerlessCaches(ctx context.Context, name string) ([]ServerlessCache, error)
	ModifyServerlessCache(ctx context.Context, change *ServerlessCacheChange) (*ServerlessCache, error)
	DeleteServerlessCache(ctx context.Context, name, finalSnapshot string) (*ServerlessCache, error)
	CreateServerlessCacheSnapshot(
		ctx context.Context, name, cacheName, kmsKeyID string, tags map[string]string,
	) (*ServerlessCacheSnapshot, error)
	DescribeServerlessCacheSnapshots(ctx context.Context, name, cacheName, snapshotType string) ([]ServerlessCacheSnapshot, error)
	DeleteServerlessCacheSnapshot(ctx context.Context, name string) (*ServerlessCacheSnapshot, error)
	CopyServerlessCacheSnapshot(ctx context.Context, source, target, kmsKeyID string, tags map[string]string) (*ServerlessCacheSnapshot, error)
	ExportServerlessCacheSnapshot(ctx context.Context, name, bucket string) (*ServerlessCacheSnapshot, error)
}
