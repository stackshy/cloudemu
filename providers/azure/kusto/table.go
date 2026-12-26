package kusto

import (
	"net/url"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

// tableChunk is how many tables a list reads under one lock.
const tableChunk = 100

// tableData is a table a client created. A row holds the ingested text of
// each column, "" for null, so a value reads back exactly after a snapshot.
// Rows are only appended.
type tableData struct {
	Name    string          `json:"name"`
	Columns []driver.Column `json:"columns"`
	Rows    [][]string      `json:"rows,omitempty"`
}

// databasePrefix starts the store key of every table of db. Kusto names are
// case-insensitive, and the escaping keeps "/" out of them.
func databasePrefix(db driver.QueryDatabase) string {
	return url.PathEscape(strings.ToLower(db.Cluster)) + "/" + url.PathEscape(strings.ToLower(db.Name)) + "/"
}

func tableKey(db driver.QueryDatabase, name string) string {
	return databasePrefix(db) + url.PathEscape(strings.ToLower(name))
}

// createTable creates a table. With merge an existing table is returned
// unchanged (.create-merge table), without it is an error.
func (m *Mock) createTable(db driver.QueryDatabase, name string, cols []driver.Column, merge bool) (tableData, error) {
	t := tableData{Name: name, Columns: cols}
	key := tableKey(db, name)

	for !m.tables.SetIfAbsent(key, t) {
		if !merge {
			return tableData{}, cerrors.Newf(cerrors.AlreadyExists, "table already exists: %s", name)
		}

		if existing, ok := m.tables.Get(key); ok {
			return existing, nil
		}
	}

	return t, nil
}

// dropTable removes a table. A missing table is an error unless ifExists is
// set.
func (m *Mock) dropTable(db driver.QueryDatabase, name string, ifExists bool) error {
	if !m.tables.Delete(tableKey(db, name)) && !ifExists {
		return tableNotFound(name)
	}

	return nil
}

// table returns a table. It is shared and read-only.
func (m *Mock) table(db driver.QueryDatabase, name string) (tableData, error) {
	t, ok := m.tables.Get(tableKey(db, name))
	if !ok {
		return tableData{}, tableNotFound(name)
	}

	return t, nil
}

// listTables returns the tables of db, ordered by name. They are shared and
// read-only.
func (m *Mock) listTables(db driver.QueryDatabase) []tableData {
	var out []tableData

	prefix := databasePrefix(db)

	m.tables.RangeFrom(prefix, tableChunk, func(key string, t tableData) bool {
		if !strings.HasPrefix(key, prefix) {
			return false
		}

		out = append(out, t)

		return true
	})

	return out
}

func tableNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "table not found: %s", name)
}
