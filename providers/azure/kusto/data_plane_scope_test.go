package kusto

import (
	"context"
	"fmt"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func assertNoTables(t *testing.T, m *Mock) {
	t.Helper()

	if rows := mustRun(t, m, ".show tables")[0].Rows; len(rows) != 0 {
		t.Fatalf(".show tables of a new database = %v, want none", rows)
	}

	if n := m.tables.Len(); n != 0 {
		t.Fatalf("%d tables are still stored", n)
	}
}

func TestResolveCluster(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	c := mustCluster(t, m, ref("rg", "Adx"), driver.ClusterInput{Location: "West US"})
	if c.URI != "https://Adx.westus.kusto.windows.net" || c.DataIngestionURI != "https://ingest-Adx.westus.kusto.windows.net" {
		t.Errorf("uris = %q, %q, want the region name in the host", c.URI, c.DataIngestionURI)
	}

	for name, want := range map[string]string{"adx.westus": "adx.westus", "ADX.WestUS": "adx.westus", "": "cloudemu", "cloudemu": "cloudemu"} {
		if got, err := m.ResolveCluster(ctx, name); err != nil || got != want {
			t.Errorf("ResolveCluster(%q) = %q, %v, want %q", name, got, err, want)
		}
	}

	for _, name := range []string{"adx.eastus", "adx", "other.westus", "cloudemu.eastus"} {
		_, err := m.ResolveCluster(ctx, name)
		assertCode(t, name, err, cerrors.NotFound)
	}
}

func TestUnknownDatabaseIsRefused(t *testing.T) {
	ctx := context.Background()
	m := newDatabaseMock(t)

	for _, db := range []driver.QueryDatabase{{Cluster: "adx.eastus", Name: "missing"}, {Cluster: "adx.eastus"}} {
		_, err := m.RunControlCommand(ctx, db, ".create table T (a:long)")
		if cerrors.GetCode(err) != cerrors.NotFound || cerrors.ReasonOf(err) != driver.ReasonEntityNotFound {
			t.Errorf("create a table in %+v: %v, want NotFound with reason EntityNotFound", db, err)
		}

		if _, err = m.RunQuery(ctx, db, "T"); cerrors.ReasonOf(err) != driver.ReasonEntityNotFound {
			t.Errorf("query %+v: %v, want reason EntityNotFound", db, err)
		}
	}

	_, err := m.RunControlCommand(ctx, driver.QueryDatabase{Cluster: "adx.westus", Name: "db"}, ".show tables")
	assertCode(t, "unknown cluster", err, cerrors.NotFound)

	if n := m.tables.Len(); n != 0 {
		t.Errorf("refused commands stored %d tables", n)
	}
}

// TestDefaultClusterHasEveryDatabase covers a client that names no cluster.
func TestDefaultClusterHasEveryDatabase(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	if _, err := m.RunControlCommand(ctx, driver.QueryDatabase{Name: "any"}, ".create table T (a:long)"); err != nil {
		t.Fatal(err)
	}

	id, err := m.ResolveCluster(ctx, "")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := m.RunQuery(ctx, driver.QueryDatabase{Cluster: id, Name: "ANY"}, "T"); err != nil {
		t.Errorf("query the table of the default cluster by its id: %v", err)
	}

	if list, err := m.ListClusters(ctx, "sub", ""); err != nil || len(list) != 0 {
		t.Errorf("clusters = %v, %v, want the default cluster not listed", list, err)
	}
}

// TestDeleteTakesTheTables makes the parent of a table again after each kind of
// delete, and keeps the tables of a neighbor whose name starts the same.
func TestDeleteTakesTheTables(t *testing.T) {
	ctx := context.Background()
	r := ref("rg", "adx")

	deletes := map[string]func(m *Mock) error{
		"database": func(m *Mock) error {
			_, err := m.DeleteDatabase(ctx, r, "DB")
			return err
		},
		"cluster": func(m *Mock) error {
			_, err := m.DeleteCluster(ctx, ref("RG", "ADX"))
			return err
		},
		"resource group": func(m *Mock) error { return m.Purge(ctx, scope.Scope{Subscription: "sub", ResourceGroup: "RG"}) },
	}

	for name, del := range deletes {
		t.Run(name, func(t *testing.T) {
			m := newDatabaseMock(t)
			mustRun(t, m, ".create table Events (id:long)")

			if err := del(m); err != nil {
				t.Fatal(err)
			}

			_, err := run(m, ".show tables")
			assertCode(t, "tables of the deleted database", err, cerrors.NotFound)

			mustCluster(t, m, r, driver.ClusterInput{})
			mustDatabase(t, m, r, "db")
			assertNoTables(t, m)
		})
	}

	t.Run("neighbors stay", func(t *testing.T) {
		m := newDatabaseMock(t)
		mustDatabase(t, m, r, "db2")
		mustCluster(t, m, ref("other", "adx"), driver.ClusterInput{Location: "westus"})
		mustDatabase(t, m, ref("other", "adx"), "db")

		neighbors := []driver.QueryDatabase{{Cluster: "adx.eastus", Name: "db2"}, {Cluster: "adx.westus", Name: "db"}, {Name: "db"}}
		for _, db := range neighbors {
			if _, err := m.RunControlCommand(ctx, db, ".create table Events (id:long)"); err != nil {
				t.Fatal(err)
			}
		}

		if _, err := m.DeleteDatabase(ctx, r, "db"); err != nil {
			t.Fatal(err)
		}

		for _, db := range neighbors {
			if _, err := m.RunQuery(ctx, db, "Events"); err != nil {
				t.Errorf("table of %+v: %v", db, err)
			}
		}
	})
}

// TestDeleteRacesTableCreates deletes a database while clients make tables in
// it: none may outlive it.
func TestDeleteRacesTableCreates(t *testing.T) {
	const rounds, writers = 20, 8

	ctx := context.Background()
	m := newDatabaseMock(t)

	for range rounds {
		var wg sync.WaitGroup

		for i := range writers {
			wg.Go(func() {
				_, err := run(m, fmt.Sprintf(".create table T%d (id:long)", i))
				if err != nil && !cerrors.IsNotFound(err) {
					t.Errorf("create a table: %v", err)
				}
			})
		}

		wg.Go(func() {
			if _, err := m.DeleteDatabase(ctx, ref("rg", "adx"), "db"); err != nil {
				t.Errorf("delete the database: %v", err)
			}
		})

		wg.Wait()
		mustDatabase(t, m, ref("rg", "adx"), "db")
		assertNoTables(t, m)
	}
}
