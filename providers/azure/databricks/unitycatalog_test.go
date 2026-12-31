package databricks

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

// fillCatalog makes one object of every Unity Catalog kind: catalog c, schema
// s, table t, volume v, credential k and location l.
func fillCatalog(t *testing.T, m *Mock, ws string) {
	t.Helper()

	ctx := context.Background()

	_, err := m.CreateCatalog(ctx, ws, driver.CatalogConfig{Name: "c", Properties: map[string]string{"a": "b"}})
	requireNoError(t, err)

	_, err = m.CreateSchema(ctx, ws, driver.SchemaConfig{Name: "s", CatalogName: "c"})
	requireNoError(t, err)

	_, err = m.CreateTable(ctx, ws, driver.TableConfig{
		Name: "t", CatalogName: "c", SchemaName: "s", Columns: json.RawMessage(`[{"name":"id"}]`),
	})
	requireNoError(t, err)

	_, err = m.CreateVolume(ctx, ws, driver.VolumeConfig{Name: "v", CatalogName: "c", SchemaName: "s"})
	requireNoError(t, err)

	_, err = m.CreateStorageCredential(ctx, ws, driver.StorageCredentialConfig{
		Name: "k", AzureManagedIdentity: json.RawMessage(`{"access_connector_id":"ac"}`),
	})
	requireNoError(t, err)

	_, err = m.CreateExternalLocation(ctx, ws, driver.ExternalLocationConfig{Name: "l", URL: "abfss://x", CredentialName: "k"})
	requireNoError(t, err)
}

func TestCatalogPerMetastore(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	one, two := workspaceIn(t, m, "one", "eastus"), workspaceIn(t, m, "two", "eastus")
	other := workspaceIn(t, m, "other", "westus2")

	fillCatalog(t, m, one)

	reads := map[string]func(ws string) error{
		"catalog":  func(ws string) error { _, err := m.GetCatalog(ctx, ws, "c"); return err },
		"schema":   func(ws string) error { _, err := m.GetSchema(ctx, ws, "c.s"); return err },
		"table":    func(ws string) error { _, err := m.GetTable(ctx, ws, "c.s.t"); return err },
		"volume":   func(ws string) error { _, err := m.GetVolume(ctx, ws, "c.s.v"); return err },
		"cred":     func(ws string) error { _, err := m.GetStorageCredential(ctx, ws, "k"); return err },
		"location": func(ws string) error { _, err := m.GetExternalLocation(ctx, ws, "l"); return err },
	}

	for name, read := range reads {
		t.Run(name, func(t *testing.T) {
			requireNoError(t, read(two))
			assertEqual(t, true, errors.IsNotFound(read(other)))
		})
	}

	// The other metastore can hold the same names.
	fillCatalog(t, m, other)

	list, err := m.ListCatalogs(ctx, other)
	requireNoError(t, err)
	assertEqual(t, 1, len(list))
}

func TestCatalogParents(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateSchema(ctx, "", driver.SchemaConfig{Name: "s", CatalogName: "c"})
	assertEqual(t, true, errors.IsNotFound(err))

	fillCatalog(t, m, "")

	_, err = m.CreateTable(ctx, "", driver.TableConfig{Name: "t", CatalogName: "c", SchemaName: "x"})
	assertEqual(t, true, errors.IsNotFound(err))

	_, err = m.CreateVolume(ctx, "", driver.VolumeConfig{Name: "v", CatalogName: "c", SchemaName: "x"})
	assertEqual(t, true, errors.IsNotFound(err))

	_, err = m.CreateExternalLocation(ctx, "", driver.ExternalLocationConfig{Name: "l2", URL: "u", CredentialName: "x"})
	assertEqual(t, true, errors.IsNotFound(err))

	assertEqual(t, true, errors.IsFailedPrecondition(m.DeleteSchema(ctx, "", "c.s", false)))
	assertEqual(t, true, errors.IsFailedPrecondition(m.DeleteCatalog(ctx, "", "c", false)))
	assertEqual(t, true, errors.IsFailedPrecondition(m.DeleteStorageCredential(ctx, "", "k", false)))

	requireNoError(t, m.DeleteCatalog(ctx, "", "c", true))
	assertEqual(t, 0, m.uc.schemas.Len()+m.uc.tables.Len()+m.uc.volumes.Len())

	requireNoError(t, m.DeleteExternalLocation(ctx, "", "l"))
	requireNoError(t, m.DeleteStorageCredential(ctx, "", "k", false))
}

func TestCatalogDefaults(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	c, err := m.CreateCatalog(driver.WithCaller(ctx, driver.Caller{ObjectID: "o", AppID: "app"}), "", driver.CatalogConfig{Name: "c"})
	requireNoError(t, err)
	assertEqual(t, "app", c.Owner)
	assertEqual(t, "OPEN", c.IsolationMode)

	list, err := m.ListSchemas(ctx, "", "c")
	requireNoError(t, err)
	assertEqual(t, 1, len(list))
	assertEqual(t, "c.default", list[0].FullName())

	_, err = m.CreateCatalog(ctx, "", driver.CatalogConfig{Name: "shared", ProviderName: "p", ShareName: "s"})
	requireNoError(t, err)

	list, err = m.ListSchemas(ctx, "", "shared")
	requireNoError(t, err)
	assertEqual(t, 0, len(list))

	for _, name := range []string{"", "a.b", "a/b", "a b"} {
		_, err = m.CreateCatalog(ctx, "", driver.CatalogConfig{Name: name})
		assertEqual(t, true, errors.IsInvalidArgument(err))
	}
}

// TestRenameMovesContent renames a catalog, then its schema: their content is
// read under the new names only.
func TestRenameMovesContent(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	fillCatalog(t, m, "")

	d, z, empty := "d", "z", ""

	c, err := m.UpdateCatalog(ctx, "", "c", driver.CatalogUpdate{NewName: &d, Comment: &empty, Properties: map[string]string{"x": "y"}})
	requireNoError(t, err)
	assertEqual(t, "y", c.Properties["x"])

	_, err = m.UpdateSchema(ctx, "", "d.s", driver.SchemaUpdate{NewName: &z})
	requireNoError(t, err)

	_, err = m.GetTable(ctx, "", "d.z.t")
	requireNoError(t, err)

	v, err := m.GetVolume(ctx, "", "d.z.v")
	requireNoError(t, err)
	assertEqual(t, "d.z.v", v.FullName())

	for _, old := range []string{"c.s.t", "d.s.t"} {
		_, err = m.GetTable(ctx, "", old)
		assertEqual(t, true, errors.IsNotFound(err))
	}

	def := "default"
	_, err = m.UpdateSchema(ctx, "", "d.z", driver.SchemaUpdate{NewName: &def})
	assertEqual(t, true, errors.IsAlreadyExists(err))

	_, err = m.UpdateCatalog(ctx, "", "c", driver.CatalogUpdate{})
	assertEqual(t, true, errors.IsNotFound(err))
}

// TestCatalogReturnsCopies changes what a call returned; the store must not see
// it.
func TestCatalogReturnsCopies(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	fillCatalog(t, m, "")

	c, err := m.GetCatalog(ctx, "", "c")
	requireNoError(t, err)

	c.Properties["a"] = "changed"

	tbl, err := m.GetTable(ctx, "", "c.s.t")
	requireNoError(t, err)

	tbl.Columns[0] = 'x'

	c, err = m.GetCatalog(ctx, "", "c")
	requireNoError(t, err)
	assertEqual(t, "b", c.Properties["a"])

	tbl, err = m.GetTable(ctx, "", "c.s.t")
	requireNoError(t, err)
	assertEqual(t, `[{"name":"id"}]`, string(tbl.Columns))
}

// TestCatalogConcurrent creates, renames and deletes in one metastore through
// two workspaces while workspaces come and go. Run with -race.
func TestCatalogConcurrent(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	ws := []string{workspaceIn(t, m, "one", "eastus"), workspaceIn(t, m, "two", "eastus")}

	var wg sync.WaitGroup

	for i := range 8 {
		wg.Go(func() {
			name, to := fmt.Sprintf("c%d", i), fmt.Sprintf("d%d", i)

			if _, err := m.CreateCatalog(ctx, ws[i%2], driver.CatalogConfig{Name: name}); err != nil {
				t.Error(err)
			}

			if _, err := m.UpdateCatalog(ctx, ws[(i+1)%2], name, driver.CatalogUpdate{NewName: &to}); err != nil {
				t.Error(err)
			}

			if _, err := m.ListSchemas(ctx, ws[i%2], ""); err != nil {
				t.Error(err)
			}
		})

		wg.Go(func() {
			cfg := validConfig()
			cfg.Name, cfg.Location = fmt.Sprintf("extra-%d", i), "westus2"

			if _, err := m.CreateWorkspace(ctx, cfg); err != nil {
				t.Error(err)
			}

			if err := m.DeleteWorkspace(ctx, cfg.ResourceGroup, cfg.Name); err != nil {
				t.Error(err)
			}
		})
	}

	wg.Wait()

	list, err := m.ListCatalogs(ctx, ws[0])
	requireNoError(t, err)
	assertEqual(t, 8, len(list))
	assertEqual(t, "d0", list[0].Name)
	assertEqual(t, 2, m.uc.metastores.Len())
}
