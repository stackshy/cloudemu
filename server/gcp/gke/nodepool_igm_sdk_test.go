package gke_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	gcpcompute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/container/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/recorder"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// TestSDKGKENodePoolNodeCountRoundTrip is the cross-service regression for GKE
// node_count drift: the Terraform google provider reads a node pool's node_count
// by summing the targetSize of the MIGs its instanceGroupUrls point at (via
// compute instanceGroupManagers). With no backing MIG the sum was always 0, so
// node_count drifted 0→N on every plan. This proves a created/resized pool emits
// instanceGroupUrls that resolve, through the compute API, to targetSize == the
// pool's node count.
func TestSDKGKENodePoolNodeCountRoundTrip(t *testing.T) {
	cloud := cloudemu.NewGCP()
	srv := gcpserver.New(gcpserver.Drivers{GKE: cloud.GKE, Compute: cloud.GCE, Operations: cloud.Operations})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	ctx := context.Background()
	project, loc := "mock-project", "us-central1-a"

	gkeSvc, err := container.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("container.NewService: %v", err)
	}

	migClient, err := gcpcompute.NewInstanceGroupManagersRESTClient(ctx,
		option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatalf("NewInstanceGroupManagersRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = migClient.Close() })

	if _, err := gkeSvc.Projects.Locations.Clusters.Create(parent(project, loc), &container.CreateClusterRequest{
		Cluster: &container.Cluster{Name: "host"},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("create cluster: %v", err)
	}

	parentClus := clusterName(project, loc, "host")
	if _, err := gkeSvc.Projects.Locations.Clusters.NodePools.Create(parentClus, &container.CreateNodePoolRequest{
		NodePool: &container.NodePool{Name: "pool", InitialNodeCount: 2},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("create node pool: %v", err)
	}

	// The node pool must advertise instanceGroupUrls; node_count resolves through
	// them, so an empty list is exactly the drift bug.
	np, err := gkeSvc.Projects.Locations.Clusters.NodePools.Get(nodePoolName(project, loc, "host", "pool")).
		Context(ctx).Do()
	if err != nil {
		t.Fatalf("get node pool: %v", err)
	}

	if len(np.InstanceGroupUrls) != 1 {
		t.Fatalf("instanceGroupUrls=%v want exactly 1", np.InstanceGroupUrls)
	}

	if got := resolveNodeCount(t, ctx, migClient, project, np.InstanceGroupUrls); got != 2 {
		t.Fatalf("resolved node_count=%d want 2 (drift bug: MIG targetSize not tracking pool)", got)
	}

	// Resize the pool; node_count must follow through the same MIG read.
	if _, err := gkeSvc.Projects.Locations.Clusters.NodePools.SetSize(nodePoolName(project, loc, "host", "pool"),
		&container.SetNodePoolSizeRequest{NodeCount: 4}).Context(ctx).Do(); err != nil {
		t.Fatalf("setSize: %v", err)
	}

	np, err = gkeSvc.Projects.Locations.Clusters.NodePools.Get(nodePoolName(project, loc, "host", "pool")).
		Context(ctx).Do()
	if err != nil {
		t.Fatalf("get node pool after resize: %v", err)
	}

	if got := resolveNodeCount(t, ctx, migClient, project, np.InstanceGroupUrls); got != 4 {
		t.Fatalf("resolved node_count after resize=%d want 4", got)
	}

	// Deleting the pool removes its backing MIG (no orphan left behind).
	if _, err := gkeSvc.Projects.Locations.Clusters.NodePools.Delete(nodePoolName(project, loc, "host", "pool")).
		Context(ctx).Do(); err != nil {
		t.Fatalf("delete node pool: %v", err)
	}

	zone, name := parseMIGURL(t, np.InstanceGroupUrls[0])
	if _, err := migClient.Get(ctx, &computepb.GetInstanceGroupManagerRequest{
		Project: project, Zone: zone, InstanceGroupManager: name,
	}); err == nil {
		t.Error("backing MIG still present after node pool delete")
	}
}

// TestSDKGKENodePoolFailsWhenItsGroupNameIsTaken covers an unmanaged instance
// group that has the name of a node pool's MIG: the create call must fail rather
// than leave the pool without its MIG.
func TestSDKGKENodePoolFailsWhenItsGroupNameIsTaken(t *testing.T) {
	cloud := cloudemu.NewGCP()
	srv := gcpserver.New(gcpserver.Drivers{GKE: cloud.GKE, Compute: cloud.GCE, Operations: cloud.Operations})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	ctx := context.Background()
	project, loc := "mock-project", "us-central1-a"

	gkeSvc, err := container.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("container.NewService: %v", err)
	}

	if _, err := gkeSvc.Projects.Locations.Clusters.Create(parent(project, loc), &container.CreateClusterRequest{
		Cluster: &container.Cluster{Name: "host"},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("create cluster: %v", err)
	}

	create := func() error {
		_, err := gkeSvc.Projects.Locations.Clusters.NodePools.Create(clusterName(project, loc, "host"),
			&container.CreateNodePoolRequest{NodePool: &container.NodePool{Name: "pool", InitialNodeCount: 1}}).Context(ctx).Do()

		return err
	}

	if err := create(); err != nil {
		t.Fatalf("create node pool: %v", err)
	}

	pool := nodePoolName(project, loc, "host", "pool")

	np, err := gkeSvc.Projects.Locations.Clusters.NodePools.Get(pool).Context(ctx).Do()
	if err != nil {
		t.Fatalf("get node pool: %v", err)
	}

	zone, name := parseMIGURL(t, np.InstanceGroupUrls[0])

	if _, err := gkeSvc.Projects.Locations.Clusters.NodePools.Delete(pool).Context(ctx).Do(); err != nil {
		t.Fatalf("delete node pool: %v", err)
	}

	if err := cloud.LB.PutGCPResource(ctx, lbdriver.GCPResource{
		Collection: lbdriver.GCPInstanceGroupCollection, Scope: zone, Name: name,
	}); err != nil {
		t.Fatalf("put unmanaged group: %v", err)
	}

	var apiErr *googleapi.Error
	if err := create(); !errors.As(err, &apiErr) || apiErr.Code != http.StatusConflict || !strings.Contains(apiErr.Message, name) {
		t.Fatalf("create node pool over an unmanaged group: %v, want 409 that names %s", err, name)
	}

	// The refused create stored no pool, so the same create works once the name
	// is free.
	if _, err := gkeSvc.Projects.Locations.Clusters.NodePools.Get(pool).Context(ctx).Do(); !errors.As(err, &apiErr) ||
		apiErr.Code != http.StatusNotFound {
		t.Fatalf("get the refused node pool: %v, want 404", err)
	}

	if err := cloud.LB.DeleteGCPResource(ctx, lbdriver.GCPInstanceGroupCollection, zone, name); err != nil {
		t.Fatalf("delete unmanaged group: %v", err)
	}

	if err := create(); err != nil {
		t.Fatalf("create node pool again: %v", err)
	}
}

// A create through the Go API is refused like one over REST, and a cluster whose
// second pool cannot get its instance group leaves no cluster and no group.
func TestGKECreateStoresNothingWhenAGroupNameIsTaken(t *testing.T) {
	cloud := cloudemu.NewGCP()
	ctx := context.Background()

	const loc, zone = "us-central1-a", "us-central1-a"

	taken := gkedriver.InstanceGroupName(loc, "c", "second")
	if err := cloud.LB.PutGCPResource(ctx, lbdriver.GCPResource{
		Collection: lbdriver.GCPInstanceGroupCollection, Scope: zone, Name: taken,
	}); err != nil {
		t.Fatalf("put unmanaged group: %v", err)
	}

	_, _, err := cloud.GKE.CreateCluster(ctx, &gkedriver.CreateClusterInput{
		Name: "c", Location: loc, NodePools: []gkedriver.NodePoolSpec{{Name: "first"}, {Name: "second"}},
	})
	if !cerrors.IsAlreadyExists(err) {
		t.Fatalf("create cluster: %v, want AlreadyExists", err)
	}

	if _, err := cloud.GKE.GetCluster(ctx, loc, "c"); !cerrors.IsNotFound(err) {
		t.Fatalf("get the refused cluster: %v, want NotFound", err)
	}

	first := gkedriver.InstanceGroupName(loc, "c", "first")
	if _, err := cloud.GCE.GetInstanceGroupManagerGCP(ctx, "", zone, first); !cerrors.IsNotFound(err) {
		t.Fatalf("group of the first pool: %v, want NotFound", err)
	}
}

// A destination conflict preserves both pools. A successful retry removes
// every old group and leaves each new group under its pool's ownership.
func TestSDKGKELocationChangeCleansEveryPool(t *testing.T) {
	rec := recorder.New(config.RealClock{})
	cloud := cloudemu.NewGCP(config.WithInterceptors(rec))
	srv := gcpserver.New(gcpserver.Drivers{GKE: cloud.GKE, Compute: cloud.GCE, Operations: cloud.Operations})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	ctx := context.Background()
	project, loc := "mock-project", "us-central1"

	const oldZone, newZone = "us-central1-a", "us-central1-b"

	gkeSvc, err := container.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("container.NewService: %v", err)
	}

	if _, err := gkeSvc.Projects.Locations.Clusters.Create(parent(project, loc), &container.CreateClusterRequest{
		Cluster: &container.Cluster{
			Name: "c", Locations: []string{oldZone},
			NodePools: []*container.NodePool{{Name: "apool", InitialNodeCount: 1}, {Name: "bpool", InitialNodeCount: 1}},
		},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("create cluster: %v", err)
	}

	if err := cloud.LB.PutGCPResource(ctx, lbdriver.GCPResource{
		Collection: lbdriver.GCPInstanceGroupCollection, Scope: newZone,
		Name: gkedriver.InstanceGroupName(loc, "c", "apool"),
	}); err != nil {
		t.Fatalf("put unmanaged group: %v", err)
	}

	_, err = gkeSvc.Projects.Locations.Clusters.Update(clusterName(project, loc, "c"), &container.UpdateClusterRequest{
		Update: &container.ClusterUpdate{DesiredLocations: []string{newZone}},
	}).Context(ctx).Do()

	var apiErr *googleapi.Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusConflict {
		t.Fatalf("update locations: %v, want 409", err)
	}

	first := gkedriver.InstanceGroupName(loc, "c", "apool")
	second := gkedriver.InstanceGroupName(loc, "c", "bpool")
	for _, name := range []string{first, second} {
		if _, err := cloud.GCE.GetInstanceGroupManagerGCP(ctx, project, oldZone, name); err != nil {
			t.Fatalf("old group %s after refused move: %v", name, err)
		}
	}

	if err := cloud.LB.DeleteGCPResource(ctx, lbdriver.GCPInstanceGroupCollection, newZone, first); err != nil {
		t.Fatalf("delete unmanaged group: %v", err)
	}

	if _, err := gkeSvc.Projects.Locations.Clusters.Update(clusterName(project, loc, "c"), &container.UpdateClusterRequest{
		Update: &container.ClusterUpdate{DesiredLocations: []string{newZone}},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("retry location change: %v", err)
	}

	for _, name := range []string{first, second} {
		if _, err := cloud.GCE.GetInstanceGroupManagerGCP(ctx, project, oldZone, name); !cerrors.IsNotFound(err) {
			t.Fatalf("old group %s after successful move: %v, want NotFound", name, err)
		}
		if _, err := cloud.GCE.GetInstanceGroupManagerGCP(ctx, project, newZone, name); err != nil {
			t.Fatalf("new group %s: %v", name, err)
		}
	}

	// Another caller takes the first pool's group name. Deleting the pool leaves it.
	if err := cloud.GCE.DeleteInstanceGroupManagerGCP(ctx, project, newZone, first); err != nil {
		t.Fatalf("delete the first pool's group: %v", err)
	}

	if err := cloud.GCE.CreateInstanceGroupManagerGCP(ctx, computedriver.GCPInstanceGroupManager{
		Project: project, Name: first, Zone: newZone, TargetSize: 3,
	}); err != nil {
		t.Fatalf("create the other caller's group: %v", err)
	}

	if _, err := gkeSvc.Projects.Locations.Clusters.NodePools.Delete(nodePoolName(project, loc, "c", "apool")).
		Context(ctx).Do(); err != nil {
		t.Fatalf("delete node pool: %v", err)
	}

	got, err := cloud.GCE.GetInstanceGroupManagerGCP(ctx, project, newZone, first)
	if err != nil || got.TargetSize != 3 {
		t.Fatalf("other caller's group after the pool delete: %+v, %v", got, err)
	}

	// The second pool owns its group, so its delete removes it.
	if _, err := gkeSvc.Projects.Locations.Clusters.NodePools.Delete(nodePoolName(project, loc, "c", "bpool")).
		Context(ctx).Do(); err != nil {
		t.Fatalf("delete the second node pool: %v", err)
	}

	if _, err := cloud.GCE.GetInstanceGroupManagerGCP(ctx, project, newZone, second); !cerrors.IsNotFound(err) {
		t.Fatalf("group of the deleted second pool: %v, want NotFound", err)
	}

	// The REST delete of a managed group keeps its recorded name.
	migs, err := gcpcompute.NewInstanceGroupManagersRESTClient(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("compute client: %v", err)
	}
	defer migs.Close()

	rec.Reset()

	if _, err := migs.Delete(ctx, &computepb.DeleteInstanceGroupManagerRequest{
		Project: project, Zone: newZone, InstanceGroupManager: first,
	}); err != nil {
		t.Fatalf("delete the managed group: %v", err)
	}

	if calls := rec.CallsFor("compute", "DeleteInstanceGroupManagerGCP"); len(calls) != 1 {
		t.Fatalf("recorded %+v, want one DeleteInstanceGroupManagerGCP", calls)
	}
}

// resolveNodeCount mirrors the Terraform google provider: sum the targetSize of
// the MIGs the instanceGroupUrls point at, divided by the URL count.
func resolveNodeCount(
	t *testing.T, ctx context.Context, client *gcpcompute.InstanceGroupManagersClient,
	project string, urls []string,
) int {
	t.Helper()

	size := 0

	for _, u := range urls {
		zone, name := parseMIGURL(t, u)

		igm, err := client.Get(ctx, &computepb.GetInstanceGroupManagerRequest{
			Project: project, Zone: zone, InstanceGroupManager: name,
		})
		if err != nil {
			t.Fatalf("MIG get for %s: %v", u, err)
		}

		size += int(igm.GetTargetSize())
	}

	if len(urls) == 0 {
		return 0
	}

	return size / len(urls)
}

// parseMIGURL extracts the zone and name from a
// .../zones/{zone}/instanceGroupManagers/{name} URL.
func parseMIGURL(t *testing.T, u string) (zone, name string) {
	t.Helper()

	parts := strings.Split(u, "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "zones" {
			zone = parts[i+1]
		}

		if parts[i] == "instanceGroupManagers" {
			name = parts[i+1]
		}
	}

	if zone == "" || name == "" {
		t.Fatalf("could not parse MIG URL %q", u)
	}

	return zone, name
}

// A Go caller's resize, zone change and deletes keep the pools' instance groups
// in step, with no REST handler in the way.
func TestGKEGoCallsKeepTheInstanceGroups(t *testing.T) {
	cloud := cloudemu.NewGCP()
	ctx := context.Background()

	const loc, oldZone, newZone = "us-central1", "us-central1-a", "us-central1-b"

	one := int64(1)

	if _, _, err := cloud.GKE.CreateCluster(ctx, &gkedriver.CreateClusterInput{
		Name: "c", Location: loc, Locations: []string{oldZone},
		NodePools: []gkedriver.NodePoolSpec{{Name: "apool", InitialNodeCount: &one}, {Name: "bpool", InitialNodeCount: &one}},
	}); err != nil {
		t.Fatalf("create cluster: %v", err)
	}

	first := gkedriver.InstanceGroupName(loc, "c", "apool")
	second := gkedriver.InstanceGroupName(loc, "c", "bpool")
	size := func(zone, name string, want int) {
		t.Helper()

		got, err := cloud.GCE.GetInstanceGroupManagerGCP(ctx, "", zone, name)
		if err != nil || got.TargetSize != want {
			t.Fatalf("group %s in %s: %+v, %v, want size %d", name, zone, got, err, want)
		}
	}
	gone := func(zone, name string) {
		t.Helper()

		if _, err := cloud.GCE.GetInstanceGroupManagerGCP(ctx, "", zone, name); !cerrors.IsNotFound(err) {
			t.Fatalf("group %s in %s: %v, want NotFound", name, zone, err)
		}
	}

	if _, err := cloud.GKE.SetNodePoolSize(ctx, loc, "c", "apool", 4); err != nil {
		t.Fatalf("resize: %v", err)
	}

	size(oldZone, first, 4)

	if _, err := cloud.GKE.SetLocations(ctx, loc, "c", []string{newZone}); err != nil {
		t.Fatalf("set locations: %v", err)
	}

	gone(oldZone, first)
	size(newZone, first, 4)

	if _, err := cloud.GKE.UpdateNodePool(ctx, loc, "c", "bpool",
		&gkedriver.UpdateNodePoolInput{Locations: []string{oldZone}}); err != nil {
		t.Fatalf("update node pool: %v", err)
	}

	gone(newZone, second)
	size(oldZone, second, 1)

	if _, err := cloud.GKE.UpdateCluster(ctx, loc, "c",
		&gkedriver.UpdateClusterInput{Locations: []string{newZone}}); err != nil {
		t.Fatalf("update cluster: %v", err)
	}

	gone(oldZone, second)
	size(newZone, second, 1)

	if _, err := cloud.GKE.DeleteNodePool(ctx, loc, "c", "apool"); err != nil {
		t.Fatalf("delete node pool: %v", err)
	}

	gone(newZone, first)

	if _, err := cloud.GKE.DeleteCluster(ctx, loc, "c"); err != nil {
		t.Fatalf("delete cluster: %v", err)
	}

	gone(newZone, second)
}

// The server pairs GKE with a different Compute service from the factory.
// Both creation paths must write to the served service, and a group deleted
// directly through Compute must disappear from the pool's URLs.
func TestSDKGKENoGroupURLsWithoutTheGroups(t *testing.T) {
	cloud, other := cloudemu.NewGCP(), cloudemu.NewGCP()
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{GKE: cloud.GKE, Compute: other.GCE, Operations: cloud.Operations}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	project, loc := "mock-project", "us-central1-a"

	gkeSvc, err := container.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("container.NewService: %v", err)
	}

	if _, err := gkeSvc.Projects.Locations.Clusters.Create(parent(project, loc), &container.CreateClusterRequest{
		Cluster: &container.Cluster{Name: "c", NodePools: []*container.NodePool{{Name: "pool", InitialNodeCount: 1}}},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("create cluster: %v", err)
	}

	migs, err := gcpcompute.NewInstanceGroupManagersRESTClient(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = migs.Close() })

	check := func(pool string, want int) {
		t.Helper()
		np, err := gkeSvc.Projects.Locations.Clusters.NodePools.Get(nodePoolName(project, loc, "c", pool)).Context(ctx).Do()
		if err != nil {
			t.Fatal(err)
		}
		if len(np.InstanceGroupUrls) != 1 || resolveNodeCount(t, ctx, migs, project, np.InstanceGroupUrls) != want {
			t.Fatalf("pool %s: URLs = %v, want one group with targetSize %d", pool, np.InstanceGroupUrls, want)
		}
		zone, name := parseMIGURL(t, np.InstanceGroupUrls[0])
		if cloud.GCE.HasNodeGroupGCP(project, zone, name) {
			t.Fatalf("pool %s also created a group in the unserved Compute service", pool)
		}
	}
	check("pool", 1)
	if _, err := gkeSvc.Projects.Locations.Clusters.NodePools.Create(clusterName(project, loc, "c"), &container.CreateNodePoolRequest{
		NodePool: &container.NodePool{Name: "extra", InitialNodeCount: 3},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("create node pool: %v", err)
	}
	check("extra", 3)

	if err := other.GCE.DeleteInstanceGroupManagerGCP(ctx, project, loc, gkedriver.InstanceGroupName(loc, "c", "pool")); err != nil {
		t.Fatal(err)
	}

	np, err := gkeSvc.Projects.Locations.Clusters.NodePools.Get(nodePoolName(project, loc, "c", "pool")).
		Context(ctx).Do()
	if err != nil {
		t.Fatalf("get node pool: %v", err)
	}

	if len(np.InstanceGroupUrls) != 0 {
		t.Fatalf("instanceGroupUrls = %v, want none", np.InstanceGroupUrls)
	}
}

// Settings patched onto a pool's managed instance group survive the GKE writes
// that resize the group, so a backend service keeps its port mapping.
func TestSDKGKENodePoolChangesKeepTheNamedPorts(t *testing.T) {
	cloud := cloudemu.NewGCP()
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{GKE: cloud.GKE, Compute: cloud.GCE, Operations: cloud.Operations}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	project, loc := "mock-project", "us-central1-a"

	gkeSvc, err := container.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("container.NewService: %v", err)
	}

	migs, err := gcpcompute.NewInstanceGroupManagersRESTClient(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = migs.Close() })

	if _, err := gkeSvc.Projects.Locations.Clusters.Create(parent(project, loc), &container.CreateClusterRequest{
		Cluster: &container.Cluster{Name: "c", NodePools: []*container.NodePool{{Name: "pool", InitialNodeCount: 1}}},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("create cluster: %v", err)
	}

	group := gkedriver.InstanceGroupName(loc, "c", "pool")
	port, number := "http", int32(8080)

	op, err := migs.Patch(ctx, &computepb.PatchInstanceGroupManagerRequest{
		Project: project, Zone: loc, InstanceGroupManager: group,
		InstanceGroupManagerResource: &computepb.InstanceGroupManager{
			NamedPorts: []*computepb.NamedPort{{Name: &port, Port: &number}},
		},
	})
	if err != nil {
		t.Fatalf("patch namedPorts: %v", err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatalf("patch namedPorts wait: %v", err)
	}

	check := func(size int32) {
		t.Helper()

		got, err := migs.Get(ctx, &computepb.GetInstanceGroupManagerRequest{
			Project: project, Zone: loc, InstanceGroupManager: group,
		})
		if err != nil {
			t.Fatal(err)
		}

		ports := got.GetNamedPorts()
		if got.GetTargetSize() != size || len(ports) != 1 || ports[0].GetName() != port || ports[0].GetPort() != number {
			t.Fatalf("group = size %d, namedPorts %v, want size %d and %s:%d", got.GetTargetSize(), ports, size, port, number)
		}
	}

	if _, err := gkeSvc.Projects.Locations.Clusters.NodePools.SetSize(nodePoolName(project, loc, "c", "pool"),
		&container.SetNodePoolSizeRequest{NodeCount: 4}).Context(ctx).Do(); err != nil {
		t.Fatalf("setSize: %v", err)
	}

	check(4)

	if _, err := gkeSvc.Projects.Locations.Clusters.Update(clusterName(project, loc, "c"), &container.UpdateClusterRequest{
		Update: &container.ClusterUpdate{DesiredMonitoringService: "none"},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("update cluster: %v", err)
	}

	check(4)
}
