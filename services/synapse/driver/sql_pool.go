package driver

import "context"

// Run states of a SQL pool.
const (
	SQLPoolOnline = "Online"
	SQLPoolPaused = "Paused"
)

// SQLPools manages the dedicated SQL pools of a workspace.
type SQLPools interface {
	// CreateOrUpdateSQLPool creates or replaces a SQL pool.
	// A replace keeps its run state, encryption and geo backup setting. A new
	// pool is not encrypted and has geo backups.
	CreateOrUpdateSQLPool(ctx context.Context, ws WorkspaceRef, name string, in *SQLPoolInput) (*SQLPool, error)
	// UpdateSQLPool changes only the fields the input sets.
	UpdateSQLPool(ctx context.Context, ws WorkspaceRef, name string, in *SQLPoolInput) (*SQLPool, error)
	// GetSQLPool returns one SQL pool.
	GetSQLPool(ctx context.Context, ws WorkspaceRef, name string) (*SQLPool, error)
	// DeleteSQLPool deletes a SQL pool.
	DeleteSQLPool(ctx context.Context, ws WorkspaceRef, name string) (existed bool, err error)
	// ListSQLPools returns the SQL pools of a workspace, ordered by name.
	ListSQLPools(ctx context.Context, ws WorkspaceRef) ([]SQLPool, error)
	// PauseSQLPool pauses a SQL pool.
	PauseSQLPool(ctx context.Context, ws WorkspaceRef, name string) (*SQLPool, error)
	// ResumeSQLPool brings a paused SQL pool online.
	ResumeSQLPool(ctx context.Context, ws WorkspaceRef, name string) (*SQLPool, error)
	// SetSQLPoolEncryption turns transparent data encryption of a SQL pool on or off.
	SetSQLPoolEncryption(ctx context.Context, ws WorkspaceRef, name string, state SettingState) (*SQLPool, error)
	// SetSQLPoolGeoBackup turns geo backups of a SQL pool on or off.
	SetSQLPoolGeoBackup(ctx context.Context, ws WorkspaceRef, name string, state SettingState) (*SQLPool, error)
}

// SQLPoolInput is the settable part of a SQL pool.
type SQLPoolInput struct {
	Location           string
	Tags               map[string]string
	SKU                *SKU
	Collation          string
	MaxSizeBytes       *int64
	CreateMode         string
	StorageAccountType string
}

// SKU is the performance level of a SQL pool, such as DW100c.
type SKU struct {
	Name     string `json:"name,omitempty"`
	Tier     string `json:"tier,omitempty"`
	Capacity *int32 `json:"capacity,omitempty"`
}

// SQLPool is a dedicated SQL pool.
type SQLPool struct {
	ID                 string            `json:"id"`
	Name               string            `json:"name"`
	Location           string            `json:"location"`
	Tags               map[string]string `json:"tags,omitempty"`
	SKU                *SKU              `json:"sku,omitempty"`
	Collation          string            `json:"collation,omitempty"`
	MaxSizeBytes       *int64            `json:"maxSizeBytes,omitempty"`
	CreateMode         string            `json:"createMode,omitempty"`
	StorageAccountType string            `json:"storageAccountType,omitempty"`
	ProvisioningState  string            `json:"provisioningState"`
	Status             string            `json:"status"`
	Encryption         SettingState      `json:"encryption"`
	GeoBackup          SettingState      `json:"geoBackup"`
}
