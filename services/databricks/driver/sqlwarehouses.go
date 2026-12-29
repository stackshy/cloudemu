package driver

import "context"

// States of a SQL warehouse.
const (
	WarehouseRunning = "RUNNING"
	WarehouseStopped = "STOPPED"
)

// SQLWarehouses is the SQL warehouses of a workspace.
// It is an optional capability of a DataPlane, found by type assertion.
type SQLWarehouses interface {
	// CreateSQLWarehouse creates a warehouse that runs at once.
	CreateSQLWarehouse(ctx context.Context, workspaceID string, cfg *SQLWarehouseConfig) (*SQLWarehouse, error)
	GetSQLWarehouse(ctx context.Context, workspaceID, id string) (*SQLWarehouse, error)
	ListSQLWarehouses(ctx context.Context, workspaceID string) ([]SQLWarehouse, error)
	EditSQLWarehouse(ctx context.Context, workspaceID, id string, edit SQLWarehouseEdit) error
	StartSQLWarehouse(ctx context.Context, workspaceID, id string) error
	StopSQLWarehouse(ctx context.Context, workspaceID, id string) error
	DeleteSQLWarehouse(ctx context.Context, workspaceID, id string) error
}

// SQLWarehouseEdit is the settings an edit changes. An empty field keeps what
// the warehouse has.
type SQLWarehouseEdit struct {
	Name        string
	ClusterSize string
	// AutoStopMins is the idle time before a stop. Zero turns it off, so nil
	// stands for a field that is not given.
	AutoStopMins   *int
	MaxNumClusters int
	MinNumClusters int
	Tags           map[string]string
}

// SQLWarehouseConfig is the settings of a new warehouse.
type SQLWarehouseConfig struct {
	SQLWarehouseEdit

	EnablePhoton            bool
	EnableServerlessCompute bool
	CreatorName             string
	WarehouseType           string
	SpotInstancePolicy      string
}

// SQLWarehouse is a SQL warehouse.
type SQLWarehouse struct {
	ID             string
	Host           string // of the workspace; empty in the default workspace, which has none
	Name           string
	ClusterSize    string
	State          string
	AutoStopMins   int
	MaxNumClusters int
	MinNumClusters int
	NumClusters    int
	Tags           map[string]string

	EnablePhoton            bool
	EnableServerlessCompute bool
	CreatorName             string
	WarehouseType           string
	SpotInstancePolicy      string
}
