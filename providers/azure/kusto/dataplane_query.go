package kusto

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/azure/kusto/kql"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

// RunQuery returns all rows of the table a query names. No operator is
// evaluated: any other query is Unimplemented.
func (m *Mock) RunQuery(_ context.Context, db driver.QueryDatabase, query string) (*driver.Table, error) {
	if err := m.requireDatabase(db); err != nil {
		return nil, err
	}

	name, ok := kql.TableName(query)
	if !ok {
		return nil, cerrors.New(cerrors.Unimplemented,
			"KQL operators are not implemented; a query can only name a table")
	}

	t, err := m.table(db, name)
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"Semantic error: SEM0100: Failed to resolve table or column expression named '%s'", name)
	}

	out := &driver.Table{Name: t.Name, Columns: append([]driver.Column(nil), t.Columns...), Rows: make([][]any, len(t.Rows))}

	for i, row := range t.Rows {
		out.Rows[i] = make([]any, len(row))
		for j, text := range row {
			out.Rows[i][j] = kql.Value(t.Columns[j].Type, text)
		}
	}

	return out, nil
}
