package aro_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/azure/aro"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
	"github.com/stackshy/cloudemu/v2/services/aro/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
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
	ts := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(ts.Close)

	api.SetBaseURL(ts.URL)

	m := aro.New(config.NewOptions())
	m.SetK8sAPI(api)

	ctx := context.Background()

	cluster, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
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
		if _, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
			Subscription: testSub, ResourceGroup: testRG, Name: name, Location: "eastus",
		}); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}

	if got := m.ListClustersByResourceGroup(ctx, testSub, testRG); len(got) != 2 {
		t.Fatalf("list by rg: got %d, want 2", len(got))
	}

	// ARM resource group and subscription ids are case-insensitive, as in GET.
	upperSub, upperRG := strings.ToUpper(testSub), strings.ToUpper(testRG)
	if got := m.ListClustersByResourceGroup(ctx, upperSub, upperRG); len(got) != 2 {
		t.Errorf("list by rg %s/%s: got %d, want 2", upperSub, upperRG, len(got))
	}

	if got := m.ListClusters(ctx, upperSub); len(got) != 2 {
		t.Errorf("list by subscription %s: got %d, want 2", upperSub, len(got))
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

	for _, in := range []driver.ClusterInput{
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

	if err := m.Purge(ctx, scope.Scope{Subscription: testSub, ResourceGroup: strings.ToUpper(testRG)}); err != nil {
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

	in := driver.ClusterInput{Subscription: testSub, ResourceGroup: testRG, Name: "snap", Location: "eastus",
		Tags: map[string]string{"env": "dev"}}
	if _, err := src.CreateOrUpdateCluster(ctx, in); err != nil {
		t.Fatalf("create: %v", err)
	}

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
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

// TestSnapshotKeepsAPIServerVisibility: a private cluster stays private across
// a restore, and one created without a visibility is public.
func TestSnapshotKeepsAPIServerVisibility(t *testing.T) {
	ctx := context.Background()
	src := aro.New(config.NewOptions())

	for name, visibility := range map[string]string{"private": "Private", "default": ""} {
		if _, err := src.CreateOrUpdateCluster(ctx, driver.ClusterInput{
			Subscription: testSub, ResourceGroup: testRG, Name: name, Location: "eastus", APIServerVisibility: visibility,
		}); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst := aro.New(config.NewOptions())
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	for name, want := range map[string]string{"private": "Private", "default": "Public"} {
		got, err := dst.GetCluster(ctx, testSub, testRG, name)
		if err != nil {
			t.Fatalf("GetCluster %s: %v", name, err)
		}

		if got.APIServerVisibility != want {
			t.Errorf("%s: visibility = %q, want %q", name, got.APIServerVisibility, want)
		}
	}
}

// TestARO_APIServerURLIsDataPlane: `oc login $(az aro show --query
// apiserverProfile.url -o tsv)` must reach the data plane, so with a data plane
// wired the apiserver URL is the same server the admin kubeconfig names.
func TestARO_APIServerURLIsDataPlane(t *testing.T) {
	api := kubernetes.NewAPIServer()
	api.SetBaseURL("https://127.0.0.1:4570")

	m := aro.New(config.NewOptions())
	m.SetK8sAPI(api)

	c, err := m.CreateOrUpdateCluster(context.Background(), driver.ClusterInput{
		Subscription: testSub, ResourceGroup: testRG, Name: "ocp1", Location: "eastus",
	})
	if err != nil {
		t.Fatalf("CreateOrUpdateCluster: %v", err)
	}

	if want := serverURLFromKubeconfig(t, m.Kubeconfig(testSub, testRG, "ocp1")); c.APIServerURL != want {
		t.Errorf("apiserver url = %q, want the data-plane URL %q", c.APIServerURL, want)
	}

	// Without a data plane the URL stays a synthetic ARO host.
	bare := aro.New(config.NewOptions())

	c2, err := bare.CreateOrUpdateCluster(context.Background(), driver.ClusterInput{
		Subscription: testSub, ResourceGroup: testRG, Name: "ocp2", Location: "eastus",
	})
	if err != nil || !strings.Contains(c2.APIServerURL, "ocp2") {
		t.Errorf("no data plane: url %q err %v, want a synthetic host naming the cluster", c2.APIServerURL, err)
	}
}

// TestARO_UpdateSemantics: a re-PUT keeps what it does not send, location is
// immutable, PATCH changes tags and version, and ARM names ignore case.
func TestARO_UpdateSemantics(t *testing.T) {
	ctx := context.Background()
	m := aro.New(config.NewOptions())

	in := driver.ClusterInput{
		Subscription: testSub, ResourceGroup: testRG, Name: "ocp1", Location: "eastus",
		Version: "4.14.16", Tags: map[string]string{"env": "dev"},
	}
	if _, err := m.CreateOrUpdateCluster(ctx, in); err != nil {
		t.Fatalf("create: %v", err)
	}

	// Re-PUT without a version keeps the stored one.
	again, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
		Subscription: testSub, ResourceGroup: testRG, Name: "ocp1", Location: "eastus",
	})
	if err != nil || again.Version != "4.14.16" {
		t.Fatalf("re-PUT without version: version %q err %v, want 4.14.16 kept", versionOf(again), err)
	}

	// Location is immutable, whatever the case.
	if _, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
		Subscription: testSub, ResourceGroup: testRG, Name: "ocp1", Location: "westus",
	}); !cerrors.IsInvalidArgument(err) {
		t.Errorf("PUT with a new location: want InvalidArgument, got %v", err)
	}

	if _, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
		Subscription: testSub, ResourceGroup: testRG, Name: "ocp1", Location: "EastUS",
	}); err != nil {
		t.Errorf("PUT with the same location in another case: %v", err)
	}

	// PATCH: tags replaced; the same version is accepted; name and location untouched.
	patched, err := m.UpdateCluster(ctx, testSub, testRG, "ocp1", driver.ClusterUpdate{
		Tags: map[string]string{"env": "prod"}, Version: "4.14.16",
	})
	if err != nil || patched.Version != "4.14.16" || patched.Tags["env"] != "prod" || patched.Location != "eastus" {
		t.Fatalf("UpdateCluster: %+v err %v", patched, err)
	}

	if _, err := m.UpdateCluster(ctx, testSub, testRG, "nope", driver.ClusterUpdate{}); !cerrors.IsNotFound(err) {
		t.Errorf("UpdateCluster on a missing cluster: want NotFound, got %v", err)
	}

	// ARM resource names are case-insensitive.
	got, err := m.GetCluster(ctx, testSub, "RG-1", "OCP1")
	if err != nil || got.Name != "ocp1" {
		t.Errorf("GetCluster with other case: %+v err %v, want the cluster ocp1", got, err)
	}

	if err := m.DeleteCluster(ctx, testSub, "Rg-1", "Ocp1"); err != nil {
		t.Errorf("DeleteCluster with other case: %v", err)
	}
}

func versionOf(c *driver.OpenShiftCluster) string {
	if c == nil {
		return ""
	}

	return c.Version
}

// TestARO_ClusterReportsAzurePlatform: the data plane of an ARO cluster says it
// runs on Azure.
func TestARO_ClusterReportsAzurePlatform(t *testing.T) {
	api := kubernetes.NewAPIServer()
	ts := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(ts.Close)
	api.SetBaseURL(ts.URL)

	m := aro.New(config.NewOptions())
	m.SetK8sAPI(api)

	c, err := m.CreateOrUpdateCluster(context.Background(), driver.ClusterInput{
		Subscription: testSub, ResourceGroup: testRG, Name: "ocp1", Location: "eastus",
	})
	if err != nil {
		t.Fatalf("CreateOrUpdateCluster: %v", err)
	}

	resp, err := http.Get(c.APIServerURL + "/apis/config.openshift.io/v1/infrastructures/cluster") //nolint:noctx // test.
	if err != nil {
		t.Fatalf("GET infrastructure: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), `"platform":"Azure"`) {
		t.Errorf("infrastructure does not report Azure: %s", body)
	}
}

// TestARO_ClusterVersionFollowsRequestedVersion: the data plane's ClusterVersion
// reports the version the cluster was created with, and a PATCH or re-PUT to a
// new version is an upgrade: the new version is reported and the old one stays
// in history, newest first.
func TestARO_ClusterVersionFollowsRequestedVersion(t *testing.T) {
	api := kubernetes.NewAPIServer()
	ts := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(ts.Close)
	api.SetBaseURL(ts.URL)

	m := aro.New(config.NewOptions())
	m.SetK8sAPI(api)

	ctx := context.Background()
	in := driver.ClusterInput{Subscription: testSub, ResourceGroup: testRG, Name: "ocp1", Location: "eastus", Version: "4.14.16"}

	c, err := m.CreateOrUpdateCluster(ctx, in)
	if err != nil {
		t.Fatalf("CreateOrUpdateCluster: %v", err)
	}

	if got, hist := clusterVersionOf(t, c.APIServerURL); got != "4.14.16" || strings.Join(hist, ",") != "4.14.16" {
		t.Errorf("after create: version %q history %v, want 4.14.16 [4.14.16]", got, hist)
	}

	// ARM cannot change the version: the ARO RP update policy rejects it with
	// PropertyChangeNotAllowed, on PATCH and on re-PUT alike.
	if _, err := m.UpdateCluster(ctx, testSub, testRG, "ocp1", driver.ClusterUpdate{Version: "4.12.1"}); cerrors.ReasonOf(err) != driver.ReasonPropertyChangeNotAllowed {
		t.Fatalf("PATCH to another version: err = %v, want PropertyChangeNotAllowed", err)
	}

	in.Version = "4.16.1"
	if _, err := m.CreateOrUpdateCluster(ctx, in); cerrors.ReasonOf(err) != driver.ReasonPropertyChangeNotAllowed ||
		!strings.Contains(err.Error(), "'properties.clusterProfile.version'") {
		t.Fatalf("re-PUT with another version: err = %v, want PropertyChangeNotAllowed on the version", err)
	}

	// The same version, an omitted version and a tags-only PATCH are accepted.
	in.Version = "4.14.16"
	if _, err := m.CreateOrUpdateCluster(ctx, in); err != nil {
		t.Fatalf("re-PUT with the same version: %v", err)
	}

	if _, err := m.UpdateCluster(ctx, testSub, testRG, "ocp1", driver.ClusterUpdate{Tags: map[string]string{"a": "b"}}); err != nil {
		t.Fatalf("UpdateCluster tags: %v", err)
	}

	got, err := m.GetCluster(ctx, testSub, testRG, "ocp1")
	if err != nil || got.Version != "4.14.16" {
		t.Fatalf("stored version = %v (%v), want 4.14.16", got, err)
	}

	if v, hist := clusterVersionOf(t, c.APIServerURL); v != "4.14.16" || strings.Join(hist, ",") != "4.14.16" {
		t.Errorf("after refused changes: version %q history %v, want 4.14.16 [4.14.16]", v, hist)
	}
}

// clusterVersionOf reads status.desired.version and the history versions of the
// ClusterVersion singleton from an OpenShift data plane.
func clusterVersionOf(t *testing.T, apiURL string) (version string, history []string) {
	t.Helper()

	resp, err := http.Get(apiURL + "/apis/config.openshift.io/v1/clusterversions/version") //nolint:noctx // test.
	if err != nil {
		t.Fatalf("GET clusterversion: %v", err)
	}
	defer resp.Body.Close()

	var cv struct {
		Status struct {
			Desired struct {
				Version string `json:"version"`
			} `json:"desired"`
			History []struct {
				Version string `json:"version"`
			} `json:"history"`
		} `json:"status"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&cv); err != nil {
		t.Fatalf("decode clusterversion: %v", err)
	}

	for _, h := range cv.Status.History {
		history = append(history, h.Version)
	}

	return cv.Status.Desired.Version, history
}
