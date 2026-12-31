package databricks

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

var _ driver.QueryHistory = (*Mock)(nil)

// ListSQLQueries returns the query history of a workspace. It is empty: a
// warehouse here runs no SQL.
func (m *Mock) ListSQLQueries(_ context.Context, workspaceID string) ([]driver.SQLQuery, error) {
	_, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	return []driver.SQLQuery{}, nil
}
