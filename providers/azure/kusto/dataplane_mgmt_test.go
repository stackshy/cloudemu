package kusto

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

func testDatabase() driver.QueryDatabase {
	return driver.QueryDatabase{Cluster: "adx.eastus", Name: "db"}
}

// newDatabaseMock returns a mock with the cluster and the database of
// testDatabase.
func newDatabaseMock(t *testing.T) *Mock {
	t.Helper()

	m, _ := newTestMock()
	mustCluster(t, m, ref("rg", "adx"), driver.ClusterInput{})
	mustDatabase(t, m, ref("rg", "adx"), "db")

	return m
}

func run(m *Mock, command string) ([]driver.Table, error) {
	return m.RunControlCommand(context.Background(), testDatabase(), command)
}

func mustRun(t *testing.T, m *Mock, command string) []driver.Table {
	t.Helper()

	tables, err := run(m, command)
	if err != nil {
		t.Fatalf("%s: %v", command, err)
	}

	return tables
}

func TestHasCmd(t *testing.T) {
	cases := []struct {
		body, keyword string
		want          bool
	}{
		{"show tables", "show tables", true},
		{"show tables", "show table", false},
		{"show table events schema", "show table", true},
		{"create table(x:long)", "create table", true},
	}

	for _, c := range cases {
		if got := hasCmd(c.body, c.keyword); got != c.want {
			t.Errorf("hasCmd(%q, %q) = %v, want %v", c.body, c.keyword, got, c.want)
		}
	}
}

func TestUnquoteName(t *testing.T) {
	cases := map[string]string{
		"Events":       "Events",
		"['My Table']": "My Table",
		`"T"`:          "T",
		"`T`":          "T",
		"  spaced  ":   "spaced",
	}

	for in, want := range cases {
		if got := unquoteName(in); got != want {
			t.Errorf("unquoteName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestControlCommandTableLifecycle(t *testing.T) {
	m := newDatabaseMock(t)

	mustRun(t, m, "  .create table Events (id:long, name:string)")

	_, err := run(m, ".create table events (id:long)")
	assertCode(t, "duplicate create", err, cerrors.AlreadyExists)

	merged := mustRun(t, m, ".create-merge table Events (id:long)")
	if got := merged[0].Rows[0][1]; got != "id:long,name:string" {
		t.Fatalf("create-merge of an existing table = %v, want its own schema", got)
	}

	if rows := mustRun(t, m, ".show tables")[0].Rows; len(rows) != 1 || rows[0][0] != "Events" || rows[0][1] != "db" {
		t.Fatalf(".show tables = %v, want Events in db", rows)
	}

	mustRun(t, m, ".drop table Events")

	_, err = run(m, ".drop table Events")
	assertCode(t, "drop a missing table", err, cerrors.NotFound)

	mustRun(t, m, ".drop table Events ifexists")
}

func TestControlCommandSchemas(t *testing.T) {
	m := newDatabaseMock(t)
	mustRun(t, m, ".create table T (a:long, b:string)")

	if got := mustRun(t, m, ".show table T cslschema")[0].Rows[0][1]; got != "a:long,b:string" {
		t.Errorf("cslschema = %v", got)
	}

	const columns = `{"Name":"T","OrderedColumns":[{"Name":"a","Type":"System.Int64","CslType":"long"},` +
		`{"Name":"b","Type":"System.String","CslType":"string"}]}`

	if got := mustRun(t, m, ".show table T schema")[0].Rows[0][1]; got != columns {
		t.Errorf("json schema = %v, want %s", got, columns)
	}

	if rows := mustRun(t, m, ".show database schema")[0].Rows; len(rows) != 2 {
		t.Errorf(".show database schema rows = %d, want one per column", len(rows))
	}

	if got := mustRun(t, m, ".show database schema as json")[0].Rows[0][0]; got != `{"Name":"db","Tables":{"T":`+columns+`}}` {
		t.Errorf("database schema as json = %v", got)
	}
}

func TestControlCommandErrors(t *testing.T) {
	m := newDatabaseMock(t)

	invalid := []string{
		"Events | count", "", ".create table Bad", ".create table (a:long)", ".create table Bad (a:nope)",
		".drop table", ".show table", ".frobnicate everything",
	}
	for _, command := range invalid {
		_, err := run(m, command)
		assertCode(t, command, err, cerrors.InvalidArgument)
	}

	_, err := run(m, ".show table Missing cslschema")
	assertCode(t, "schema of a missing table", err, cerrors.NotFound)
}

// TestTablesAreKeptPerQueryDatabase checks that cluster and database names are
// case-insensitive and that names holding the key separator stay apart.
func TestTablesAreKeptPerQueryDatabase(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	for _, c := range []struct{ name, database string }{
		{"clusterA", "db1"}, {"clusterA", "db2"}, {"clusterB", "db1"}, {"a/b", "c"}, {"a", "b/c"},
	} {
		mustCluster(t, m, ref("rg", c.name), driver.ClusterInput{})
		mustDatabase(t, m, ref("rg", c.name), c.database)
	}

	create := func(cluster, name string) error {
		cluster += ".eastus"
		_, err := m.RunControlCommand(ctx, driver.QueryDatabase{Cluster: cluster, Name: name}, ".create table T (a:long)")
		return err
	}

	if err := create("clusterA", "db1"); err != nil {
		t.Fatal(err)
	}

	assertCode(t, "same database, other case", create("clustera", "DB1"), cerrors.AlreadyExists)

	for _, db := range [][2]string{{"clusterA", "db2"}, {"clusterB", "db1"}, {"a/b", "c"}, {"a", "b/c"}} {
		if err := create(db[0], db[1]); err != nil {
			t.Errorf("create in %v: %v, want a separate table set", db, err)
		}
	}
}
