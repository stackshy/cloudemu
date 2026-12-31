//go:build unix

package main

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	databricks "github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/service/catalog"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

const otherAzLocation = "westus2"

// dbxRegions creates two workspaces in one region and a third in another, and
// returns a client for each.
func dbxRegions(ctx context.Context, inst *servetest.Instance, prefix string) (one, two, other *databricks.WorkspaceClient, err error) {
	var ws [3]*databricks.WorkspaceClient

	for i, at := range []string{azLocation, azLocation, otherAzLocation} {
		host, err := dbxWorkspaceIn(ctx, inst, fmt.Sprintf("%s-%d", prefix, i), at)
		if err != nil {
			return nil, nil, nil, err
		}

		if ws[i], err = databricksClient(inst, host); err != nil {
			return nil, nil, nil, err
		}
	}

	return ws[0], ws[1], ws[2], nil
}

// dbxCatalogScope is S29: workspaces of one region share a metastore and so a
// catalog; a workspace of another region has another metastore.
func dbxCatalogScope(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	one, two, other, err := dbxRegions(ctx, inst, "s29")
	if err != nil {
		return err
	}

	if _, err := one.Catalogs.Create(ctx, catalog.CreateCatalog{Name: "s29", Comment: "shared"}); err != nil {
		return fmt.Errorf("create a catalog: %w", err)
	}

	got, err := two.Catalogs.GetByName(ctx, "s29")
	if err != nil {
		return fmt.Errorf("read the catalog in a workspace of the same metastore: %w", err)
	}

	if got.Comment != "shared" {
		return fmt.Errorf("%w: catalog comment %q in the second workspace", errUnexpected, got.Comment)
	}

	list, err := other.Catalogs.ListAll(ctx, catalog.ListCatalogsRequest{})

	return dbxHidden("catalog", len(list), err, func() error {
		_, err := other.Catalogs.GetByName(ctx, "s29")
		return err
	})
}

// dbxSchemaScope is S30: the same for a schema of a catalog that both
// metastores have.
func dbxSchemaScope(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	one, two, other, err := dbxRegions(ctx, inst, "s30")
	if err != nil {
		return err
	}

	if _, err := one.Catalogs.Create(ctx, catalog.CreateCatalog{Name: "s30"}); err != nil {
		return fmt.Errorf("create a catalog: %w", err)
	}

	if _, err := one.Schemas.Create(ctx, catalog.CreateSchema{CatalogName: "s30", Name: "orders"}); err != nil {
		return fmt.Errorf("create a schema: %w", err)
	}

	if _, err := two.Schemas.GetByFullName(ctx, "s30.orders"); err != nil {
		return fmt.Errorf("read the schema in a workspace of the same metastore: %w", err)
	}

	_, err = other.Schemas.GetByFullName(ctx, "s30.orders")

	return wantAPIError("schema visible in the other metastore", err, http.StatusNotFound, "RESOURCE_DOES_NOT_EXIST")
}

// dbxMetastoreScope is S31: a new workspace is assigned to the metastore of
// its region, which its first workspace brings along; an unassigned workspace
// has no Unity Catalog.
func dbxMetastoreScope(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	one, two, other, err := dbxRegions(ctx, inst, "s31")
	if err != nil {
		return err
	}

	first, err := one.Metastores.Current(ctx)
	if err != nil {
		return fmt.Errorf("current metastore of a new workspace: %w", err)
	}

	second, err := two.Metastores.Current(ctx)
	if err != nil {
		return fmt.Errorf("current metastore of the second workspace: %w", err)
	}

	third, err := other.Metastores.Summary(ctx)
	if err != nil {
		return fmt.Errorf("metastore summary in the other region: %w", err)
	}

	if first.MetastoreId != second.MetastoreId || first.MetastoreId == third.MetastoreId || third.Region != otherAzLocation {
		return fmt.Errorf("%w: metastores %s and %s in %s, %s in %s", errUnexpected,
			first.MetastoreId, second.MetastoreId, azLocation, third.MetastoreId, third.Region)
	}

	_, err = one.Metastores.Create(ctx, catalog.CreateMetastore{Name: "s31", Region: azLocation})
	if err := wantAPIError("a second metastore in a region", err, http.StatusBadRequest, ""); err != nil {
		return err
	}

	if err := two.Metastores.Unassign(ctx, catalog.UnassignRequest{
		WorkspaceId: second.WorkspaceId, MetastoreId: second.MetastoreId,
	}); err != nil {
		return fmt.Errorf("unassign the second workspace: %w", err)
	}

	_, err = two.Catalogs.ListAll(ctx, catalog.ListCatalogsRequest{})

	return wantAPIError("catalogs of an unassigned workspace", err, http.StatusNotFound, "METASTORE_DOES_NOT_EXIST")
}
