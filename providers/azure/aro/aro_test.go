package aro_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/azure/aro"
	"github.com/stackshy/cloudemu/v2/services/kubernetes"
)

const (
	testSub = "sub-1"
	testRG  = "rg-1"
)

// serverURLFromKubeconfig extracts the cluster server URL from a rendered
// kubeconfig.
func serverURLFromKubeconfig(t *testing.T, kubeconfig []byte) string {
	t.Helper()

	for _, line := range strings.Split(string(kubeconfig), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "server:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "server:"))
		}
	}

	t.Fatalf("no server URL in kubeconfig:\n%s", kubeconfig)

	return ""
}

// TestARO_CreateGetDelete_WithDataPlane is the end-to-end provisioning story:
// creating an ARO cluster backs it with a real OpenShift data plane whose
// kubeconfig reaches the OpenShift API; deleting it tears the data plane down.
func TestARO_CreateGetDelete_WithDataPlane(t *testing.T) {
	api := kubernetes.NewAPIServer()
	ts := httptest.NewServer(api)
	t.Cleanup(ts.Close)

	api.SetBaseURL(ts.URL)

	m := aro.New(config.NewOptions())
	m.SetK8sAPI(api)

	ctx := context.Background()

	cluster, err := m.CreateOrUpdateCluster(ctx, aro.ClusterInput{
		Subscription: testSub, ResourceGroup: testRG, Name: "ocp1", Location: "eastus",
	})
	if err != nil {
		t.Fatalf("CreateOrUpdateCluster: %v", err)
	}

	if cluster.ProvisioningState != "Succeeded" {
		t.Errorf("provisioningState: got %q, want Succeeded", cluster.ProvisioningState)
	}

	if cluster.Version != "4.16.0" {
		t.Errorf("version: got %q, want 4.16.0", cluster.Version)
	}

	// The kubeconfig must reach a real OpenShift-flavored data plane: hitting the
	// ClusterVersion singleton through it proves the cluster was registered with
	// FlavorOpenShift (a plain Kubernetes cluster would 404 that path).
	server := serverURLFromKubeconfig(t, m.Kubeconfig(testSub, testRG, "ocp1"))
	if !strings.Contains(server, "/k8s/") {
		t.Fatalf("kubeconfig server %q does not point at the data plane", server)
	}

	resp, err := http.Get(server + "/apis/config.openshift.io/v1/clusterversions/version") //nolint:noctx // test.
	if err != nil {
		t.Fatalf("GET clusterversion via kubeconfig: %v", err)
	}

	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clusterversion via ARO kubeconfig: status %d, want 200 (OpenShift data plane not provisioned)",
			resp.StatusCode)
	}

	// Get returns the stored cluster.
	got, err := m.GetCluster(ctx, testSub, testRG, "ocp1")
	if err != nil {
		t.Fatalf("GetCluster: %v", err)
	}

	if got.ID == "" || !strings.Contains(got.ID, "Microsoft.RedHatOpenShift") {
		t.Errorf("cluster ID malformed: %q", got.ID)
	}

	// Delete tears down the data plane.
	if err := m.DeleteCluster(ctx, testSub, testRG, "ocp1"); err != nil {
		t.Fatalf("DeleteCluster: %v", err)
	}

	if _, err := m.GetCluster(ctx, testSub, testRG, "ocp1"); err == nil {
		t.Error("GetCluster after delete: want error, got nil")
	}

	after, err := http.Get(server + "/apis/config.openshift.io/v1/clusterversions/version") //nolint:noctx // test.
	if err != nil {
		t.Fatalf("GET after delete: %v", err)
	}

	after.Body.Close()

	if after.StatusCode != http.StatusNotFound {
		t.Errorf("data plane after delete: status %d, want 404 (deregistered)", after.StatusCode)
	}
}

// TestARO_ListAndFallbackKubeconfig covers listing and the no-data-plane
// kubeconfig fallback.
func TestARO_ListAndFallbackKubeconfig(t *testing.T) {
	m := aro.New(config.NewOptions()) // no k8sAPI wired
	ctx := context.Background()

	for _, name := range []string{"a", "b"} {
		if _, err := m.CreateOrUpdateCluster(ctx, aro.ClusterInput{
			Subscription: testSub, ResourceGroup: testRG, Name: name, Location: "eastus",
		}); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}

	if got := m.ListClustersByResourceGroup(ctx, testSub, testRG); len(got) != 2 {
		t.Fatalf("list by rg: got %d, want 2", len(got))
	}

	// No data plane wired -> sentinel kubeconfig, still structurally valid.
	kc := string(m.Kubeconfig(testSub, testRG, "a"))
	if !strings.Contains(kc, "ARO-DATAPLANE-NOT-IMPLEMENTED") {
		t.Errorf("fallback kubeconfig missing sentinel:\n%s", kc)
	}
}

// TestARO_PurgeResourceGroup asserts the resource-group cascade removes only
// the clusters of that group (case-insensitive match) and deregisters their
// data planes, while a same-named group in another subscription keeps its
// cluster.
func TestARO_PurgeResourceGroup(t *testing.T) {
	ctx := context.Background()

	k8s := kubernetes.NewAPIServer()
	k8s.SetBaseURL("https://127.0.0.1:4570")

	m := aro.New(config.NewOptions())
	m.SetK8sAPI(k8s)

	for _, in := range []aro.ClusterInput{
		{Subscription: testSub, ResourceGroup: testRG, Name: "gone-1", Location: "eastus"},
		{Subscription: testSub, ResourceGroup: testRG, Name: "gone-2", Location: "eastus"},
		{Subscription: "sub-2", ResourceGroup: testRG, Name: "kept", Location: "eastus"},
	} {
		if _, err := m.CreateOrUpdateCluster(ctx, in); err != nil {
			t.Fatalf("create %s: %v", in.Name, err)
		}
	}

	goneURL := serverURLFromKubeconfig(t, m.Kubeconfig(testSub, testRG, "gone-1"))
	goneUID := goneURL[strings.LastIndex(goneURL, "/")+1:]

	if err := m.PurgeResourceGroup(ctx, testSub, strings.ToUpper(testRG)); err != nil {
		t.Fatalf("PurgeResourceGroup: %v", err)
	}

	if got := m.ListClustersByResourceGroup(ctx, testSub, testRG); len(got) != 0 {
		t.Errorf("clusters left in purged group: %d, want 0", len(got))
	}

	if k8s.Lookup(goneUID) != nil {
		t.Errorf("purged cluster's data plane %s is still registered", goneUID)
	}

	if _, err := m.GetCluster(ctx, "sub-2", testRG, "kept"); err != nil {
		t.Errorf("cluster in another subscription was purged: %v", err)
	}
}

// TestARO_SnapshotRoundTrip asserts Snapshot -> Restore keeps every cluster
// under its key and keeps the data-plane UID, so the restored kubeconfig
// points at the same cluster.
func TestARO_SnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()

	k8s := kubernetes.NewAPIServer()
	k8s.SetBaseURL("https://127.0.0.1:4570")

	src := aro.New(config.NewOptions())
	src.SetK8sAPI(k8s)

	in := aro.ClusterInput{Subscription: testSub, ResourceGroup: testRG, Name: "snap", Location: "eastus",
		Tags: map[string]string{"env": "dev"}}
	if _, err := src.CreateOrUpdateCluster(ctx, in); err != nil {
		t.Fatalf("create: %v", err)
	}

	raw, err := src.Snapshot(ctx, true)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst := aro.New(config.NewOptions())
	dst.SetK8sAPI(k8s)

	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	got, err := dst.GetCluster(ctx, testSub, testRG, "snap")
	if err != nil {
		t.Fatalf("GetCluster after restore: %v", err)
	}

	if got.Tags["env"] != "dev" || got.Version == "" {
		t.Errorf("restored cluster lost fields: %+v", got)
	}

	want := serverURLFromKubeconfig(t, src.Kubeconfig(testSub, testRG, "snap"))
	if have := serverURLFromKubeconfig(t, dst.Kubeconfig(testSub, testRG, "snap")); have != want {
		t.Errorf("restored kubeconfig server = %q, want %q (data-plane UID lost)", have, want)
	}
}
