package driver

import "context"

// QueryHistory is the SQL statements that ran in a workspace.
// It is an optional capability of a DataPlane, found by type assertion.
type QueryHistory interface {
	ListSQLQueries(ctx context.Context, workspaceID string) ([]SQLQuery, error)
}

// SQLQuery is a statement that ran on a SQL warehouse.
type SQLQuery struct {
	ID          string
	WarehouseID string
	Text        string
	Status      string
}
