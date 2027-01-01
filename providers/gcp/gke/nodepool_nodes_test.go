package gke

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
)

const nodeZoneRegion = "us-central1"

func listK8sNodes(t *testing.T, base string) []corev1.Node {
	t.Helper()

	resp, err := http.Get(base + "/api/v1/nodes") //nolint:noctx,gosec // loopback test server
	if err != nil {
		t.Fatalf("list nodes: %v", err)
	}
	defer resp.Body.Close()

	var list corev1.NodeList
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatalf("decode nodes: %v", err)
	}

	return list.Items
}

func newNodeMock(t *testing.T) (*Mock, *kubernetes.APIServer) {
	t.Helper()

	api := kubernetes.NewAPIServer()
	srv := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(srv.Close)
	api.SetBaseURL(srv.URL)

	m := newTestMock()
	m.SetK8sAPI(api)

	return m, api
}

func countByPool(nodes []corev1.Node) map[string]int {
	out := map[string]int{}
	for i := range nodes {
		out[nodes[i].Labels["cloud.google.com/gke-nodepool"]]++
	}

	return out
}

func TestNodePoolNodesFollowSizeZonesAndDelete(t *testing.T) {
	ctx := context.Background()
	m, _ := newNodeMock(t)

	if _, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{
		Name: "c1", Location: nodeZoneRegion, InitialNodeCount: int64Ptr(1),
	}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	base := m.Endpoint(nodeZoneRegion, "c1")
	if got := countByPool(listK8sNodes(t, base)); got["default-pool"] != 3 || len(got) != 1 {
		t.Fatalf("after create = %v, want 3 default-pool nodes and no bootstrap node", got)
	}

	if _, _, err := m.CreateNodePool(ctx, nodeZoneRegion, "c1", &gkedriver.NodePoolSpec{
		Name: "gpu", InitialNodeCount: int64Ptr(2), MachineType: "n2-standard-8",
		NodeConfigExtra: map[string]json.RawMessage{
			taintsKey: json.RawMessage(`[{"key":"dedicated","value":"gpu","effect":"NO_SCHEDULE"}]`),
		},
		Labels: map[string]string{"team": "ml"},
	}); err != nil {
		t.Fatalf("CreateNodePool: %v", err)
	}

	nodes := listK8sNodes(t, base)
	if got := countByPool(nodes); got["gpu"] != 6 {
		t.Fatalf("gpu nodes = %v, want 6", got)
	}

	var node *corev1.Node
	for i := range nodes {
		if nodes[i].Labels["cloud.google.com/gke-nodepool"] == "gpu" {
			node = &nodes[i]
			break
		}
	}

	if !strings.HasPrefix(node.Name, "gke-c1-gpu-") || !strings.HasPrefix(node.Spec.ProviderID, "gce://") ||
		node.Status.NodeInfo.KubeletVersion != "v"+gkedriver.StubMasterVer || node.Labels["team"] != "ml" ||
		node.Labels["node.kubernetes.io/instance-type"] != "n2-standard-8" || node.Status.Capacity.Cpu().Value() != 8 {
		t.Fatalf("unexpected node: %s %s %+v %v", node.Name, node.Spec.ProviderID, node.Status.NodeInfo, node.Labels)
	}

	if len(node.Spec.Taints) != 1 || node.Spec.Taints[0].Effect != corev1.TaintEffectNoSchedule {
		t.Fatalf("taints = %v", node.Spec.Taints)
	}

	if _, err := m.SetNodePoolSize(ctx, nodeZoneRegion, "c1", "gpu", 1); err != nil {
		t.Fatalf("SetNodePoolSize: %v", err)
	}

	if got := countByPool(listK8sNodes(t, base)); got["gpu"] != 3 {
		t.Fatalf("after resize = %v, want 3 gpu nodes", got)
	}

	if _, err := m.SetLocations(ctx, nodeZoneRegion, "c1", []string{"us-central1-a"}); err != nil {
		t.Fatalf("SetLocations: %v", err)
	}

	if got := countByPool(listK8sNodes(t, base)); got["gpu"] != 1 || got["default-pool"] != 1 {
		t.Fatalf("after setLocations = %v, want one node per pool", got)
	}

	if _, err := m.DeleteNodePool(ctx, nodeZoneRegion, "c1", "gpu"); err != nil {
		t.Fatalf("DeleteNodePool: %v", err)
	}

	if got := countByPool(listK8sNodes(t, base)); got["gpu"] != 0 || got["default-pool"] != 1 {
		t.Fatalf("after delete = %v", got)
	}
}

func TestZeroNodeClusterHasNoNodes(t *testing.T) {
	m, _ := newNodeMock(t)

	if _, _, err := m.CreateCluster(context.Background(), &gkedriver.CreateClusterInput{
		Name: "c1", Location: "us-central1-a", InitialNodeCount: int64Ptr(0),
	}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if nodes := listK8sNodes(t, m.Endpoint("us-central1-a", "c1")); len(nodes) != 0 {
		t.Fatalf("nodes = %d, want none", len(nodes))
	}
}

func TestNodeCountLimits(t *testing.T) {
	ctx := context.Background()
	m, _ := newNodeMock(t)
	huge := int64Ptr(200000)

	_, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{Name: "c1", Location: nodeZoneRegion, InitialNodeCount: huge})
	assertInvalid(t, "create", err)

	if _, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{
		Name: "c1", Location: "us-central1-a", InitialNodeCount: int64Ptr(1),
	}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	_, _, err = m.CreateNodePool(ctx, "us-central1-a", "c1", &gkedriver.NodePoolSpec{Name: "p", InitialNodeCount: huge})
	assertInvalid(t, "create pool", err)

	_, _, err = m.CreateNodePool(ctx, "us-central1-a", "c1", &gkedriver.NodePoolSpec{Name: "p", AutoscalingOn: true, AutoscalingMax: 1001})
	assertInvalid(t, "autoscaling max", err)

	_, err = m.SetNodePoolSize(ctx, "us-central1-a", "c1", "default-pool", 1001)
	assertInvalid(t, "setSize", err)

	_, err = m.SetNodePoolAutoscaling(ctx, "us-central1-a", "c1", "default-pool", true, 1, 1001)
	assertInvalid(t, "setAutoscaling", err)

	_, err = m.UpdateCluster(ctx, "us-central1-a", "c1", &gkedriver.UpdateClusterInput{
		Autoscaling: &gkedriver.PoolAutoscaling{Enabled: true, MaxNodeCount: 1001},
	})
	assertInvalid(t, "desired autoscaling", err)

	_, err = m.SetLocations(ctx, "us-central1-a", "c1", []string{"us-central1-a", "us-central1-a"})
	assertInvalid(t, "repeated zone", err)

	// 22 full pools over three zones pass the per-cluster limit.
	pools := make([]gkedriver.NodePool, 22)
	for i := range pools {
		pools[i] = gkedriver.NodePool{Location: nodeZoneRegion, NodeCount: maxNodesPerPoolZone}
	}

	assertInvalid(t, "cluster total", checkClusterTotal(nil, pools))
	assertInvalid(t, "autopilot total", checkClusterTotal(&gkedriver.Autopilot{Enabled: true}, pools[:2]))
}

func assertInvalid(t *testing.T, what string, err error) {
	t.Helper()

	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("%s: err = %v, want InvalidArgument", what, err)
	}
}

func TestThousandNodesPerZoneHaveUniqueNames(t *testing.T) {
	ctx := context.Background()
	m, _ := newNodeMock(t)

	if _, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{
		Name: "c1", Location: "us-central1-a", InitialNodeCount: int64Ptr(maxNodesPerPoolZone),
	}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	names := map[string]bool{}
	for _, n := range listK8sNodes(t, m.Endpoint("us-central1-a", "c1")) {
		names[n.Name] = true
	}

	if len(names) != maxNodesPerPoolZone {
		t.Fatalf("unique names = %d, want %d", len(names), maxNodesPerPoolZone)
	}

	if _, err := m.DeleteNodePool(ctx, "us-central1-a", "c1", "default-pool"); err != nil {
		t.Fatalf("DeleteNodePool: %v", err)
	}

	if nodes := listK8sNodes(t, m.Endpoint("us-central1-a", "c1")); len(nodes) != 0 {
		t.Fatalf("nodes after delete = %d", len(nodes))
	}
}

// A data plane restored from a snapshot without pool Nodes gets them.
func TestRestoreBuildsMissingNodes(t *testing.T) {
	ctx := context.Background()
	m, api := newNodeMock(t)

	if _, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{
		Name: "c1", Location: nodeZoneRegion, InitialNodeCount: int64Ptr(1),
	}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	state := api.Lookup(m.k8sUIDs[clusterKey(nodeZoneRegion, "c1")])
	for _, zone := range gkedriver.DefaultLocations(nodeZoneRegion) {
		state.SyncNodePool(kubernetes.NodePool{Name: "default-pool/" + zone})
	}

	raw, err := snapshottest.Take(ctx, api, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	if err := api.Restore(ctx, raw); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	if got := countByPool(listK8sNodes(t, m.Endpoint(nodeZoneRegion, "c1"))); got["default-pool"] != 3 {
		t.Fatalf("after restore = %v, want 3", got)
	}
}

func TestNodeConfigValidation(t *testing.T) {
	m := newTestMock()

	for _, extra := range []map[string]json.RawMessage{
		{taintsKey: json.RawMessage(`[{"key":"a","effect":"NoSchedule"}]`)},
		{taintsKey: json.RawMessage(`[{"effect":"NO_SCHEDULE"}]`)},
		{kubeletConfigKey: json.RawMessage(`{"cpuManagerPolicy":"dynamic"}`)},
		{workloadMetadataKey: json.RawMessage(`{"mode":"SECURE"}`)},
	} {
		_, _, err := m.CreateCluster(context.Background(), &gkedriver.CreateClusterInput{
			Name: "c1", Location: nodeZoneRegion, NodeConfig: &gkedriver.NodeConfigSpec{Extra: extra},
		})
		if !cerrors.IsInvalidArgument(err) {
			t.Fatalf("%s: err = %v, want InvalidArgument", extra, err)
		}
	}
}

func TestShapeAndReservations(t *testing.T) {
	cases := []struct {
		machineType string
		vcpu, mem   int
	}{
		{"e2-medium", 2, 4096}, {"e2-standard-4", 4, 16384}, {"n1-standard-2", 2, 7680},
		{"n2-highmem-8", 8, 65536}, {"n2-custom-6-20480", 6, 20480}, {"mystery", 2, 4096},
	}

	for _, c := range cases {
		s := shapeOf(c.machineType)
		if s.vcpu != c.vcpu || s.memMiB != c.mem {
			t.Fatalf("shapeOf(%s) = %+v", c.machineType, s)
		}
	}

	// 25% of 4 GiB plus 20% of 4 GiB.
	if got := reservedMemoryMiB(8192); got != 1843 {
		t.Fatalf("reservedMemoryMiB(8192) = %d", got)
	}
}

// A long Node sync of one cluster must not stall the others.
func TestNodeSyncIsPerCluster(t *testing.T) {
	ctx := context.Background()
	m, _ := newNodeMock(t)

	busy := m.clusterSyncFor(clusterKey("us-central1-a", "busy"))
	busy.mu.Lock()
	defer busy.mu.Unlock()

	if _, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{
		Name: "other", Location: "us-central1-a", InitialNodeCount: int64Ptr(2),
	}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if nodes := listK8sNodes(t, m.Endpoint("us-central1-a", "other")); len(nodes) != 2 {
		t.Fatalf("nodes = %d, want 2", len(nodes))
	}
}
