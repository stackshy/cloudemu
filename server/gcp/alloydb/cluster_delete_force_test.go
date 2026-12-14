package alloydb_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	gapic "cloud.google.com/go/alloydb/apiv1"
	"cloud.google.com/go/alloydb/apiv1/alloydbpb"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2/config"
	alloyprov "github.com/stackshy/cloudemu/v2/providers/gcp/alloydb"
	alloysrv "github.com/stackshy/cloudemu/v2/server/gcp/alloydb"
)

func newGapicClient(t *testing.T) *gapic.AlloyDBAdminClient {
	t.Helper()

	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion(testLocation), config.WithProjectID(testProject))

	ts := httptest.NewServer(alloysrv.New(alloyprov.New(opts)))
	t.Cleanup(ts.Close)

	c, err := gapic.NewAlloyDBAdminRESTClient(context.Background(),
		option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatalf("NewAlloyDBAdminRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

// seedCluster creates cluster id, with one PRIMARY instance "i1" when
// withInstance is set.
func seedCluster(t *testing.T, c *gapic.AlloyDBAdminClient, id string, withInstance bool) {
	t.Helper()

	ctx := context.Background()

	op, err := c.CreateCluster(ctx, &alloydbpb.CreateClusterRequest{
		Parent:    parent(),
		ClusterId: id,
		Cluster: &alloydbpb.Cluster{
			NetworkConfig: &alloydbpb.Cluster_NetworkConfig{Network: "projects/" + testProject + "/global/networks/default"},
			InitialUser:   &alloydbpb.UserPassword{User: "postgres", Password: "secret"},
		},
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if _, err = op.Wait(ctx); err != nil {
		t.Fatalf("CreateCluster wait: %v", err)
	}

	if !withInstance {
		return
	}

	iop, err := c.CreateInstance(ctx, &alloydbpb.CreateInstanceRequest{
		Parent:     parent() + "/clusters/" + id,
		InstanceId: "i1",
		Instance:   &alloydbpb.Instance{},
	})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}

	if _, err = iop.Wait(ctx); err != nil {
		t.Fatalf("CreateInstance wait: %v", err)
	}
}

func clusterExists(c *gapic.AlloyDBAdminClient, id string) bool {
	_, err := c.GetCluster(context.Background(), &alloydbpb.GetClusterRequest{Name: parent() + "/clusters/" + id})

	return err == nil
}

func TestGapicDeleteClusterWithInstancesNeedsForce(t *testing.T) {
	c := newGapicClient(t)
	ctx := context.Background()
	name := parent() + "/clusters/c1"

	seedCluster(t, c, "c1", true)

	_, err := c.DeleteCluster(ctx, &alloydbpb.DeleteClusterRequest{Name: name})
	if err == nil {
		t.Fatal("DeleteCluster without force on a cluster with instances succeeded, want FAILED_PRECONDITION")
	}

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != http.StatusBadRequest || !strings.Contains(gerr.Body, "FAILED_PRECONDITION") {
		t.Errorf("err = %v, want HTTP 400 FAILED_PRECONDITION", err)
	}

	if !clusterExists(c, "c1") {
		t.Error("cluster was deleted by the rejected request")
	}

	if _, err = c.GetInstance(ctx, &alloydbpb.GetInstanceRequest{Name: name + "/instances/i1"}); err != nil {
		t.Errorf("instance was removed by the rejected request: %v", err)
	}
}

func TestGapicDeleteClusterForceCascades(t *testing.T) {
	c := newGapicClient(t)
	ctx := context.Background()
	name := parent() + "/clusters/c1"

	seedCluster(t, c, "c1", true)

	op, err := c.DeleteCluster(ctx, &alloydbpb.DeleteClusterRequest{Name: name, Force: true})
	if err != nil {
		t.Fatalf("DeleteCluster force: %v", err)
	}

	if err = op.Wait(ctx); err != nil {
		t.Fatalf("DeleteCluster force wait: %v", err)
	}

	if clusterExists(c, "c1") {
		t.Error("cluster still exists after force delete")
	}

	if _, err = c.GetInstance(ctx, &alloydbpb.GetInstanceRequest{Name: name + "/instances/i1"}); err == nil {
		t.Error("instance still exists after force delete")
	}
}

func TestGapicDeleteEmptyClusterWithoutForce(t *testing.T) {
	c := newGapicClient(t)
	ctx := context.Background()

	seedCluster(t, c, "c1", false)

	op, err := c.DeleteCluster(ctx, &alloydbpb.DeleteClusterRequest{Name: parent() + "/clusters/c1"})
	if err != nil {
		t.Fatalf("DeleteCluster: %v", err)
	}

	if err = op.Wait(ctx); err != nil {
		t.Fatalf("DeleteCluster wait: %v", err)
	}

	if clusterExists(c, "c1") {
		t.Error("empty cluster still exists after delete")
	}
}

func TestGapicRefetchedOperationUnpacks(t *testing.T) {
	c := newGapicClient(t)
	ctx := context.Background()

	op, err := c.CreateCluster(ctx, &alloydbpb.CreateClusterRequest{
		Parent:    parent(),
		ClusterId: "c1",
		Cluster: &alloydbpb.Cluster{
			NetworkConfig: &alloydbpb.Cluster_NetworkConfig{Network: "projects/" + testProject + "/global/networks/default"},
		},
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	re := c.CreateClusterOperation(op.Name())

	got, err := re.Wait(ctx)
	if err != nil {
		t.Fatalf("re-fetched create Wait: %v", err)
	}

	if !strings.HasSuffix(got.GetName(), "/clusters/c1") {
		t.Errorf("re-fetched cluster name = %q", got.GetName())
	}

	if _, err = re.Metadata(); err != nil {
		t.Errorf("re-fetched metadata: %v", err)
	}

	del, err := c.DeleteCluster(ctx, &alloydbpb.DeleteClusterRequest{Name: parent() + "/clusters/c1"})
	if err != nil {
		t.Fatalf("DeleteCluster: %v", err)
	}

	if err = c.DeleteClusterOperation(del.Name()).Wait(ctx); err != nil {
		t.Errorf("re-fetched delete Wait: %v", err)
	}
}
