package nosql_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

func createNamedTable(t *testing.T, m interface {
	CreateOCITable(context.Context, driver.OCITableSpec) (*driver.OCITable, error)
}, name string) {
	t.Helper()

	_, err := m.CreateOCITable(context.Background(), driver.OCITableSpec{
		Name:          name,
		CompartmentID: compartmentA,
		DDLStatement:  "CREATE TABLE " + name + " (id INTEGER, a STRING, PRIMARY KEY(id))",
		Limits:        provisioned(),
	})
	require.NoError(t, err)
}

func tableNames(tables []driver.OCITable) []string {
	names := make([]string, 0, len(tables))
	for _, table := range tables {
		names = append(names, table.Name)
	}

	return names
}

func TestListOCITablesNameFilterWildcards(t *testing.T) {
	m, _ := newMock(t)
	for _, name := range []string{"users", "orders", "user_logs"} {
		createNamedTable(t, m, name)
	}

	tests := []struct {
		name   string
		filter string
		expect []string
	}{
		{name: "empty", filter: "", expect: []string{"orders", "user_logs", "users"}},
		{name: "part of a name", filter: "user", expect: []string{}},
		{name: "star", filter: "user*", expect: []string{"user_logs", "users"}},
		{name: "one character", filter: "user?", expect: []string{"users"}},
		{name: "character set", filter: "[ou]*", expect: []string{"orders", "user_logs", "users"}},
		{name: "full name", filter: "users", expect: []string{"users"}},
		{name: "case insensitive", filter: "USER*", expect: []string{"user_logs", "users"}},
		{name: "no match", filter: "zzz*", expect: []string{}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := m.ListOCITables(context.Background(), compartmentA, tc.filter)
			require.NoError(t, err)
			assert.Equal(t, tc.expect, tableNames(got))
		})
	}

	_, err := m.ListOCITables(context.Background(), compartmentA, "[a")
	require.Error(t, err)
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))
}

func TestListOCIIndexesNameFilterWildcards(t *testing.T) {
	m, _ := newMock(t)
	createNamedTable(t, m, "users")

	_, err := m.CreateOCIIndex(context.Background(), compartmentA, "users",
		driver.OCIIndexSpec{Name: "idx_a", Columns: []string{"a"}}, false)
	require.NoError(t, err)
	_, err = m.CreateOCIIndex(context.Background(), compartmentA, "users",
		driver.OCIIndexSpec{Name: "by_id", Columns: []string{"id"}}, false)
	require.NoError(t, err)

	tests := []struct {
		name   string
		filter string
		expect []string
	}{
		{name: "empty", filter: "", expect: []string{"by_id", "idx_a"}},
		{name: "star", filter: "idx*", expect: []string{"idx_a"}},
		{name: "one character", filter: "idx_?", expect: []string{"idx_a"}},
		{name: "character set", filter: "[bi]*", expect: []string{"by_id", "idx_a"}},
		{name: "full name", filter: "idx_a", expect: []string{"idx_a"}},
		{name: "part of a name", filter: "idx", expect: []string{}},
		{name: "case insensitive", filter: "IDX*", expect: []string{"idx_a"}},
		{name: "no match", filter: "zzz*", expect: []string{}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := m.ListOCIIndexes(context.Background(), compartmentA, "users", tc.filter)
			require.NoError(t, err)

			names := make([]string, 0, len(got))
			for i := range got {
				names = append(names, got[i].Name)
			}

			assert.Equal(t, tc.expect, names)
		})
	}

	_, err = m.ListOCIIndexes(context.Background(), compartmentA, "users", "[a")
	require.Error(t, err)
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))
}
