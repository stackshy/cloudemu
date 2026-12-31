package spanner_test

import (
	"context"
	"net/http/httptest"
	"testing"

	instance "cloud.google.com/go/spanner/admin/instance/apiv1"
	"cloud.google.com/go/spanner/admin/instance/apiv1/instancepb"
	"google.golang.org/api/option"
	"google.golang.org/protobuf/proto"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	spannerprovider "github.com/stackshy/cloudemu/v2/providers/gcp/spanner"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestInstanceOperationAfterRestore: the instance admin client polls an
// operation of the server that went away on one that restored its state.
func TestInstanceOperationAfterRestore(t *testing.T) {
	ctx := t.Context()
	opts := config.NewOptions(config.WithProjectID(project))

	serve := func() (*spannerprovider.Mock, *operations.Mock, *instance.InstanceAdminClient) {
		ops := operations.New(opts.Clock, operations.Limits{})
		store := spannerprovider.New(opts, ops)
		ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Spanner: store}))
		t.Cleanup(ts.Close)

		client, err := instance.NewInstanceAdminRESTClient(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = client.Close() })

		return store, ops, client
	}

	src, srcOps, before := serve()

	create, err := before.CreateInstance(ctx, &instancepb.CreateInstanceRequest{
		Parent: "projects/" + project, InstanceId: "main",
		Instance: &instancepb.Instance{
			Config: "projects/" + project + "/instanceConfigs/regional-us-central1", DisplayName: "kept", NodeCount: 2,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	want, err := create.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}

	dst, dstOps, after := serve()
	carry(t, src, dst)
	carry(t, srcOps, dstOps)

	got, err := after.CreateInstanceOperation(create.Name()).Poll(ctx)
	if err != nil || !proto.Equal(got, want) {
		t.Fatalf("operation %s after restore = %v, %v; want %v", create.Name(), got, err, want)
	}
}

// carry restores the snapshot of src into dst.
func carry(t *testing.T, src, dst snapshot.Snapshottable) {
	t.Helper()

	seg, err := snapshottest.Take(context.Background(), src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	if err := dst.Restore(context.Background(), seg); err != nil {
		t.Fatal(err)
	}
}
