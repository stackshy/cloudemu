package appsync_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/appsync/driver"
)

func TestSchemaAndResolversSurviveSnapshotRestore(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)
	api := createAPI(t, m, "snap")

	if _, err := m.StartSchemaCreation(ctx, api.APIID, []byte("type Query { a: String }")); err != nil {
		t.Fatalf("StartSchemaCreation: %v", err)
	}

	if _, err := m.CreateDataSource(ctx, &driver.CreateDataSourceInput{APIID: api.APIID, Name: "none", Type: driver.DataSourceNone}); err != nil {
		t.Fatalf("CreateDataSource: %v", err)
	}

	if _, err := m.CreateResolver(ctx, &driver.ResolverInput{
		APIID: api.APIID, TypeName: "Query", FieldName: "a", DataSourceName: "none", RequestMappingTemplate: "{}",
	}); err != nil {
		t.Fatalf("CreateResolver: %v", err)
	}

	blob, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	restored := newMock(t)
	if err = restored.Restore(ctx, blob); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	st, err := restored.GetSchemaCreationStatus(ctx, api.APIID)
	if err != nil || st.Status != driver.SchemaSuccess {
		t.Fatalf("status after restore = %+v, %v", st, err)
	}

	r, err := restored.GetResolver(ctx, api.APIID, "Query", "a")
	if err != nil || r.Kind != driver.ResolverUnit || r.ResolverArn == "" {
		t.Fatalf("resolver after restore = %+v, %v", r, err)
	}

	if _, err = restored.GetType(ctx, api.APIID, "Query", driver.FormatSDL); err != nil {
		t.Fatalf("GetType after restore: %v", err)
	}
}

func TestResolverNeedsSchema(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)
	api := createAPI(t, m, "noschema")

	_, err := m.CreateResolver(ctx, &driver.ResolverInput{APIID: api.APIID, TypeName: "Query", FieldName: "a"})
	if err == nil {
		t.Fatal("CreateResolver without a schema succeeded")
	}
}
