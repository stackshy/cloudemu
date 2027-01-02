package managedcassandra_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cosmos/armcosmos/v3"
)

func TestSDKDeleteAnswersNoContent(t *testing.T) {
	f := newFactory(t)
	cc := f.NewCassandraClustersClient()
	dcc := f.NewCassandraDataCentersClient()
	ctx := lroCtx(t)

	cluster, err := cc.BeginCreateUpdate(ctx, "rg1", "cass", armcosmos.ClusterResource{
		Location:   to.Ptr("eastus"),
		Properties: &armcosmos.ClusterResourceProperties{DelegatedManagementSubnetID: to.Ptr("/subnets/sn")},
	}, nil)
	if err != nil {
		t.Fatalf("create cluster: %v", err)
	}

	if _, err := cluster.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("create cluster poll: %v", err)
	}

	dc, err := dcc.BeginCreateUpdate(ctx, "rg1", "cass", "dc1", armcosmos.DataCenterResource{
		Properties: &armcosmos.DataCenterResourceProperties{DataCenterLocation: to.Ptr("eastus"), NodeCount: to.Ptr[int32](3)},
	}, nil)
	if err != nil {
		t.Fatalf("create data center: %v", err)
	}

	if _, err := dc.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("create data center poll: %v", err)
	}

	deleteCluster := func(name string) {
		t.Helper()
		requireNoContent(t, func(ctx context.Context) error {
			p, err := cc.BeginDelete(ctx, "rg1", name, nil)
			if err != nil {
				return err
			}

			_, err = p.PollUntilDone(ctx, nil)

			return err
		})
	}
	deleteDataCenter := func(cluster, name string) {
		t.Helper()
		requireNoContent(t, func(ctx context.Context) error {
			p, err := dcc.BeginDelete(ctx, "rg1", cluster, name, nil)
			if err != nil {
				return err
			}

			_, err = p.PollUntilDone(ctx, nil)

			return err
		})
	}

	deleteCluster("ghost")
	deleteDataCenter("cass", "ghost")
	deleteDataCenter("ghost", "dc1")

	gotDC, err := dcc.Get(ctx, "rg1", "cass", "dc1", nil)
	if err != nil || deref(gotDC.Name) != "dc1" {
		t.Fatalf("get data center: name = %q, err = %v", deref(gotDC.Name), err)
	}

	deleteDataCenter("cass", "dc1")

	_, err = dcc.Get(ctx, "rg1", "cass", "dc1", nil)
	requireResourceNotFound(t, err)

	deleteDataCenter("cass", "dc1")

	gotCluster, err := cc.Get(ctx, "rg1", "cass", nil)
	if err != nil || deref(gotCluster.Name) != "cass" {
		t.Fatalf("get cluster: name = %q, err = %v", deref(gotCluster.Name), err)
	}

	deleteCluster("cass")

	_, err = cc.Get(ctx, "rg1", "cass", nil)
	requireResourceNotFound(t, err)

	deleteCluster("cass")
}

func requireNoContent(t *testing.T, del func(context.Context) error) {
	t.Helper()

	var resp *http.Response
	if err := del(runtime.WithCaptureResponse(context.Background(), &resp)); err != nil {
		t.Errorf("delete: %v", err)
		return
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	if resp.StatusCode != http.StatusNoContent || len(body) != 0 {
		t.Errorf("delete: status = %d, body = %q, want 204 and no body", resp.StatusCode, body)
	}
}

func requireResourceNotFound(t *testing.T, err error) {
	t.Helper()

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusNotFound || respErr.ErrorCode != "ResourceNotFound" {
		t.Errorf("get after delete: got %v, want 404 ResourceNotFound", err)
	}
}
