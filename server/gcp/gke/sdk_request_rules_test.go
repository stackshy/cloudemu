// Real-container-SDK tests of the rules GKE enforces on cluster and operation
// requests: field validation, label fingerprints, and operation cancel and scope.

package gke_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"google.golang.org/api/container/v1"
	"google.golang.org/api/googleapi"
)

// TestSDKGKEControlPlaneCIDRValidation proves create and update refuse a control
// plane range that is not a /28 and authorized networks that are not CIDR blocks.
func TestSDKGKEControlPlaneCIDRValidation(t *testing.T) {
	e := newBatchEnv(t)
	loc := "us-central1"
	clusters := e.svc.Projects.Locations.Clusters
	networks := func(cidr string) *container.MasterAuthorizedNetworksConfig {
		return &container.MasterAuthorizedNetworksConfig{
			Enabled:    true,
			CidrBlocks: []*container.CidrBlock{{CidrBlock: "10.0.0.0/8"}, {CidrBlock: cidr}},
		}
	}
	endpoints := func(cidr string) *container.ControlPlaneEndpointsConfig {
		return &container.ControlPlaneEndpointsConfig{
			IpEndpointsConfig: &container.IPEndpointsConfig{AuthorizedNetworksConfig: networks(cidr)},
		}
	}
	private := func(cidr string) *container.PrivateClusterConfig {
		return &container.PrivateClusterConfig{EnablePrivateNodes: true, MasterIpv4CidrBlock: cidr}
	}

	e.create(t, loc, &container.Cluster{
		Name: "ok", PrivateClusterConfig: private("172.16.0.0/28"), MasterAuthorizedNetworksConfig: networks("203.0.113.5/32"),
	})

	creates := map[string]struct {
		cluster *container.Cluster
		bad     string
	}{
		"wide control plane range":    {&container.Cluster{PrivateClusterConfig: private("172.16.0.0/24")}, "172.16.0.0/24"},
		"narrow control plane range":  {&container.Cluster{PrivateClusterConfig: private("172.16.0.0/29")}, "172.16.0.0/29"},
		"IPv6 control plane range":    {&container.Cluster{PrivateClusterConfig: private("fd00::/28")}, "fd00::/28"},
		"authorized network":          {&container.Cluster{MasterAuthorizedNetworksConfig: networks("not-a-cidr")}, "not-a-cidr"},
		"empty authorized network":    {&container.Cluster{MasterAuthorizedNetworksConfig: networks("")}, `cidr_blocks[1].cidr_block': ""`},
		"endpoint authorized network": {&container.Cluster{ControlPlaneEndpointsConfig: endpoints("10.0.0.0/33")}, "10.0.0.0/33"},
	}

	for name, tc := range creates {
		tc.cluster.Name = "bad"

		_, err := clusters.Create(parent(batchProject, loc),
			&container.CreateClusterRequest{Cluster: tc.cluster}).Context(e.ctx).Do()
		wantRefusal(t, "create: "+name, err, "INVALID_ARGUMENT", tc.bad)
	}

	updates := map[string]struct {
		update *container.ClusterUpdate
		bad    string
	}{
		"control plane range": {
			&container.ClusterUpdate{DesiredPrivateClusterConfig: private("172.16.0.0/24")}, "172.16.0.0/24",
		},
		"authorized network": {
			&container.ClusterUpdate{DesiredMasterAuthorizedNetworksConfig: networks("999.999.999.999/99")}, "999.999.999.999/99",
		},
		"endpoint authorized network": {
			&container.ClusterUpdate{DesiredControlPlaneEndpointsConfig: endpoints("nope")}, "nope",
		},
	}

	for name, tc := range updates {
		_, err := clusters.Update(clusterName(batchProject, loc, "ok"),
			&container.UpdateClusterRequest{Update: tc.update}).Context(e.ctx).Do()
		wantRefusal(t, "update: "+name, err, "INVALID_ARGUMENT", tc.bad)
	}

	got := e.get(t, loc, "ok")
	if cidr := got.PrivateClusterConfig.MasterIpv4CidrBlock; cidr != "172.16.0.0/28" {
		t.Errorf("masterIpv4CidrBlock = %q after refused updates, want 172.16.0.0/28", cidr)
	}

	if cidr := got.MasterAuthorizedNetworksConfig.CidrBlocks[1].CidrBlock; cidr != "203.0.113.5/32" {
		t.Errorf("authorized network = %q after refused updates, want 203.0.113.5/32", cidr)
	}

	if _, err := clusters.Update(clusterName(batchProject, loc, "ok"), &container.UpdateClusterRequest{
		Update: &container.ClusterUpdate{DesiredControlPlaneEndpointsConfig: endpoints("192.168.0.0/16")},
	}).Context(e.ctx).Do(); err != nil {
		t.Errorf("update with valid CIDR blocks: %v", err)
	}
}

// wantRefusal checks that err is a 400 with the google.rpc status and that its
// message names the offending value.
func wantRefusal(t *testing.T, what string, err error, status, inMessage string) {
	t.Helper()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) {
		t.Errorf("%s: err = %v, want a googleapi.Error", what, err)

		return
	}

	if gerr.Code != http.StatusBadRequest || !strings.Contains(gerr.Body, `"`+status+`"`) ||
		!strings.Contains(gerr.Message, inMessage) {
		t.Errorf("%s: got %d %s, want 400 %s naming %s", what, gerr.Code, gerr.Body, status, inMessage)
	}
}

// TestSDKGKESetVerbsReportUpdateCluster proves the label, master auth, network
// policy and maintenance policy verbs report UPDATE_CLUSTER: GKE documents their
// own operation types as unused.
func TestSDKGKESetVerbsReportUpdateCluster(t *testing.T) {
	e := newBatchEnv(t)
	e.create(t, "us-central1", &container.Cluster{Name: "c1"})

	name := clusterName(batchProject, "us-central1", "c1")
	clusters := e.svc.Projects.Locations.Clusters

	verbs := map[string]func() (*container.Operation, error){
		"setResourceLabels": func() (*container.Operation, error) {
			return clusters.SetResourceLabels(name, &container.SetLabelsRequest{
				ResourceLabels:   map[string]string{"env": "prod"},
				LabelFingerprint: e.get(t, "us-central1", "c1").LabelFingerprint,
			}).Context(e.ctx).Do()
		},
		"setMasterAuth": func() (*container.Operation, error) {
			return clusters.SetMasterAuth(name, &container.SetMasterAuthRequest{
				Action: "SET_USERNAME", Update: &container.MasterAuth{Username: "admin"},
			}).Context(e.ctx).Do()
		},
		"setNetworkPolicy": func() (*container.Operation, error) {
			return clusters.SetNetworkPolicy(name, &container.SetNetworkPolicyRequest{
				NetworkPolicy: &container.NetworkPolicy{Provider: "CALICO", Enabled: true},
			}).Context(e.ctx).Do()
		},
		"setMaintenancePolicy": func() (*container.Operation, error) {
			return clusters.SetMaintenancePolicy(name, &container.SetMaintenancePolicyRequest{
				MaintenancePolicy: &container.MaintenancePolicy{},
			}).Context(e.ctx).Do()
		},
	}

	for verb, call := range verbs {
		op, err := call()
		if err != nil {
			t.Errorf("%s: %v", verb, err)

			continue
		}

		if op.OperationType != "UPDATE_CLUSTER" {
			t.Errorf("%s operationType = %q, want UPDATE_CLUSTER", verb, op.OperationType)
		}
	}
}

// TestSDKGKECancelOperation proves a cancel is accepted only for a node pool
// upgrade that still runs, which then ends DONE with error code 1 (CANCELLED),
// and that a refused cancel leaves the operation as it was.
func TestSDKGKECancelOperation(t *testing.T) {
	svc, project, fc := newAsyncSDKClient(t)
	ctx := context.Background()
	loc := "us-central1"
	operations := svc.Projects.Locations.Operations
	opName := func(op *container.Operation) string { return parent(project, loc) + "/operations/" + op.Name }
	cancel := func(op *container.Operation) error {
		_, err := operations.Cancel(opName(op), &container.CancelOperationRequest{}).Context(ctx).Do()
		return err
	}
	wantOp := func(op *container.Operation, status string, errorCode int64) {
		t.Helper()

		got, err := operations.Get(opName(op)).Context(ctx).Do()
		if err != nil {
			t.Fatalf("operations.get: %v", err)
		}

		var code int64
		if got.Error != nil {
			code = got.Error.Code
		}

		if got.Status != status || code != errorCode {
			t.Fatalf("%s = (%s, error code %d), want (%s, %d)", got.OperationType, got.Status, code, status, errorCode)
		}
	}
	upgrade := func() *container.Operation {
		t.Helper()

		op, err := svc.Projects.Locations.Clusters.NodePools.Update(nodePoolName(project, loc, "prod", "default-pool"),
			&container.UpdateNodePoolRequest{NodeVersion: "-", ImageType: "COS_CONTAINERD"}).Context(ctx).Do()
		if err != nil {
			t.Fatalf("nodePools.update: %v", err)
		}

		return op
	}

	create, err := svc.Projects.Locations.Clusters.Create(parent(project, loc), &container.CreateClusterRequest{
		Cluster: &container.Cluster{Name: "prod"},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("clusters.create: %v", err)
	}

	wantRefusal(t, "cancel a running create", cancel(create), "FAILED_PRECONDITION", create.Name)
	wantOp(create, "RUNNING", 0)
	fc.Advance(time.Minute)
	wantRefusal(t, "cancel a finished create", cancel(create), "FAILED_PRECONDITION", create.Name)
	wantOp(create, "DONE", 0)

	finished := upgrade()
	fc.Advance(time.Minute)
	wantRefusal(t, "cancel a finished upgrade", cancel(finished), "FAILED_PRECONDITION", finished.Name)
	wantOp(finished, "DONE", 0)

	running := upgrade()
	for range 2 { // a repeated cancel changes nothing
		if err := cancel(running); err != nil {
			t.Fatalf("cancel a running upgrade: %v", err)
		}

		wantOp(running, "ABORTING", 1)
	}

	fc.Advance(time.Minute)
	wantOp(running, "DONE", 1)

	clusterUpgrade, err := svc.Projects.Locations.Clusters.Update(clusterName(project, loc, "prod"),
		&container.UpdateClusterRequest{Update: &container.ClusterUpdate{
			DesiredNodeVersion: "-", DesiredNodePoolId: "default-pool",
		}}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("clusters.update: %v", err)
	}

	if clusterUpgrade.Status != "RUNNING" {
		t.Fatalf("clusters.update status = %s, want RUNNING", clusterUpgrade.Status)
	}

	if err := cancel(clusterUpgrade); err != nil {
		t.Fatalf("cancel a running cluster node upgrade: %v", err)
	}

	wantOp(clusterUpgrade, "ABORTING", 1)
	fc.Advance(time.Minute)
	wantOp(clusterUpgrade, "DONE", 1)
}

// TestSDKGKECreateRejectsDuplicateNodePoolNames proves a create that names one
// node pool twice is refused and stores nothing.
func TestSDKGKECreateRejectsDuplicateNodePoolNames(t *testing.T) {
	e := newBatchEnv(t)
	loc := "us-central1"
	create := func(second string) error {
		_, err := e.svc.Projects.Locations.Clusters.Create(parent(batchProject, loc), &container.CreateClusterRequest{
			Cluster: &container.Cluster{Name: "c1", NodePools: []*container.NodePool{
				{Name: "pool-a", InitialNodeCount: 1}, {Name: second, InitialNodeCount: 3},
			}},
		}).Context(e.ctx).Do()

		return err
	}

	wantRefusal(t, "duplicate pool name", create("pool-a"), "INVALID_ARGUMENT", `cluster.node_pools[1].name': "pool-a"`)

	// The refused create left no cluster behind, so the name is still free.
	if err := create("pool-b"); err != nil {
		t.Fatalf("create with distinct pool names: %v", err)
	}

	if pools := e.get(t, loc, "c1").NodePools; len(pools) != 2 {
		t.Fatalf("got %d node pools, want 2", len(pools))
	}
}

// TestSDKGKESetResourceLabelsRequiresFingerprint proves a label change without
// the current labelFingerprint is refused and leaves the labels as they were.
func TestSDKGKESetResourceLabelsRequiresFingerprint(t *testing.T) {
	e := newBatchEnv(t)
	loc := "us-central1"
	e.create(t, loc, &container.Cluster{Name: "c1", ResourceLabels: map[string]string{"env": "dev"}})

	set := func(fingerprint string) error {
		_, err := e.svc.Projects.Locations.Clusters.SetResourceLabels(clusterName(batchProject, loc, "c1"),
			&container.SetLabelsRequest{ResourceLabels: map[string]string{"env": "prod"}, LabelFingerprint: fingerprint}).
			Context(e.ctx).Do()

		return err
	}

	wantRefusal(t, "missing fingerprint", set(""), "FAILED_PRECONDITION", "labelFingerprint")
	wantRefusal(t, "stale fingerprint", set("stale"), "FAILED_PRECONDITION", `"stale"`)

	got := e.get(t, loc, "c1")
	if got.ResourceLabels["env"] != "dev" {
		t.Fatalf("labels = %v after refused changes, want env=dev", got.ResourceLabels)
	}

	if err := set(got.LabelFingerprint); err != nil {
		t.Fatalf("current fingerprint: %v", err)
	}
}

// TestSDKGKEOperationsScopedToLocation proves an operation is found only under
// the location it was started in, for get and for cancel.
func TestSDKGKEOperationsScopedToLocation(t *testing.T) {
	svc, project, _ := newAsyncSDKClient(t)
	ctx := context.Background()
	operations := svc.Projects.Locations.Operations

	if _, err := svc.Projects.Locations.Clusters.Create(parent(project, "us-central1"), &container.CreateClusterRequest{
		Cluster: &container.Cluster{Name: "prod"},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("clusters.create: %v", err)
	}

	op, err := svc.Projects.Locations.Clusters.NodePools.Rollback(nodePoolName(project, "us-central1", "prod", "default-pool"),
		&container.RollbackNodePoolUpgradeRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("nodePools.rollback: %v", err)
	}

	right := parent(project, "us-central1") + "/operations/" + op.Name
	wrong := parent(project, "europe-west1") + "/operations/" + op.Name

	_, getErr := operations.Get(wrong).Context(ctx).Do()
	_, cancelErr := operations.Cancel(wrong, &container.CancelOperationRequest{}).Context(ctx).Do()

	for call, err := range map[string]error{"get": getErr, "cancel": cancelErr} {
		var gerr *googleapi.Error
		if !errors.As(err, &gerr) || gerr.Code != http.StatusNotFound {
			t.Errorf("%s through the wrong location: err = %v, want 404", call, err)
		}
	}

	got, err := operations.Get(right).Context(ctx).Do()
	if err != nil || got.Status != "RUNNING" {
		t.Fatalf("get through its own location = %+v, %v, want RUNNING", got, err)
	}

	if _, err := operations.Cancel(right, &container.CancelOperationRequest{}).Context(ctx).Do(); err != nil {
		t.Fatalf("cancel through its own location: %v", err)
	}
}
