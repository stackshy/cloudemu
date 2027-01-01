package firestore_test

import (
	"net/http/httptest"
	"testing"

	admin "cloud.google.com/go/firestore/apiv1/admin"
	"cloud.google.com/go/firestore/apiv1/admin/adminpb"
	"cloud.google.com/go/longrunning/autogen/longrunningpb"
	"google.golang.org/api/option"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

func adminClientOf(t *testing.T, p *gcp.Provider) *admin.FirestoreAdminClient {
	t.Helper()

	ts := httptest.NewServer(gcpserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	c, err := admin.NewFirestoreAdminRESTClient(t.Context(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

// TestAdminOperationsAfterRestore: a restore into a new provider keeps the
// database, the index and the operations that made them.
func TestAdminOperationsAfterRestore(t *testing.T) {
	const database = "projects/demo/databases/mydb"

	ctx := t.Context()
	src, dst := cloudemu.NewGCP(config.WithGCPProjects("demo")), cloudemu.NewGCP(config.WithGCPProjects("demo"))
	before := adminClientOf(t, src)

	createDB, err := before.CreateDatabase(ctx, &adminpb.CreateDatabaseRequest{
		Parent: "projects/demo", DatabaseId: "mydb", Database: &adminpb.Database{LocationId: "nam5", Type: adminpb.Database_FIRESTORE_NATIVE},
	})
	if err != nil {
		t.Fatal(err)
	}

	createIndex, err := before.CreateIndex(ctx, &adminpb.CreateIndexRequest{
		Parent: database + "/collectionGroups/c",
		Index: &adminpb.Index{QueryScope: adminpb.Index_COLLECTION, Fields: []*adminpb.Index_IndexField{
			{FieldPath: "a", ValueMode: &adminpb.Index_IndexField_Order_{Order: adminpb.Index_IndexField_ASCENDING}},
			{FieldPath: "b", ValueMode: &adminpb.Index_IndexField_Order_{Order: adminpb.Index_IndexField_ASCENDING}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	index, err := createIndex.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}

	ops := map[string]*longrunningpb.Operation{}

	for _, name := range []string{createDB.Name(), createIndex.Name()} {
		if ops[name], err = before.GetOperation(ctx, &longrunningpb.GetOperationRequest{Name: name}); err != nil {
			t.Fatal(err)
		}
	}

	meta := &adminpb.IndexOperationMetadata{}
	if err := ops[createIndex.Name()].GetMetadata().UnmarshalTo(meta); err != nil || meta.GetIndex() != index.GetName() {
		t.Errorf("index operation metadata = %v, %v; want index %s", meta, err, index.GetName())
	}

	restoreInto(t, src, dst)

	after := adminClientOf(t, dst)

	for name, want := range ops {
		got, err := after.GetOperation(ctx, &longrunningpb.GetOperationRequest{Name: name})
		if err != nil || !proto.Equal(got, want) {
			t.Errorf("operation after the restore = %v, %v; want %v", got, err, want)
		}
	}

	if got, err := after.GetIndex(ctx, &adminpb.GetIndexRequest{Name: index.GetName()}); err != nil || !proto.Equal(got, index) {
		t.Errorf("index after the restore = %v, %v; want %v", got, err, index)
	}

	if err := after.DeleteOperation(ctx, &longrunningpb.DeleteOperationRequest{Name: createDB.Name()}); err != nil {
		t.Fatal(err)
	}

	if _, err := after.GetOperation(ctx, &longrunningpb.GetOperationRequest{Name: createDB.Name()}); status.Code(err) != codes.NotFound {
		t.Errorf("deleted operation: %v, want NotFound", err)
	}
}

func restoreInto(t *testing.T, src, dst *gcp.Provider) {
	t.Helper()

	from, err := src.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	to, err := dst.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	snap, err := persisttest.Export(t.Context(), map[string]persist.Services{"gcp": from}, persist.Options{})
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Restore(t.Context(), snap, map[string]persist.Services{"gcp": to}); err != nil {
		t.Fatal(err)
	}
}
