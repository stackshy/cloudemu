package kubernetes_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
)

func TestAPIServer_RegisterAndLookup(t *testing.T) {
	api := kubernetes.NewAPIServer()

	uid, state := api.RegisterCluster()
	if uid == "" {
		t.Fatal("RegisterCluster returned empty UID")
	}

	if state == nil {
		t.Fatal("RegisterCluster returned nil state")
	}

	if got := api.Lookup(uid); got != state {
		t.Fatalf("Lookup returned %p, want %p", got, state)
	}

	api.DeregisterCluster(uid)

	if got := api.Lookup(uid); got != nil {
		t.Fatalf("Lookup after deregister: got %p, want nil", got)
	}
}

func TestAPIServer_UnknownClusterReturns404(t *testing.T) {
	api := kubernetes.NewAPIServer()
	ts := httptest.NewServer(k8sserver.New(api))

	t.Cleanup(ts.Close)

	resp := mustDo(t, http.MethodGet, ts.URL+"/k8s/does-not-exist/api/v1/namespaces", nil)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status: got %d, want 404", resp.StatusCode)
	}
}

func TestNamespace_CreateGetListDelete(t *testing.T) {
	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterCluster()
	ts := httptest.NewServer(k8sserver.New(api))

	t.Cleanup(ts.Close)

	base := ts.URL + "/k8s/" + uid

	// Create
	ns := &corev1.Namespace{
		TypeMeta:   metav1.TypeMeta{Kind: "Namespace", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{Name: "demo"},
	}
	body, _ := json.Marshal(ns)

	resp := mustDo(t, http.MethodPost, base+"/api/v1/namespaces", body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create status: got %d, want 201", resp.StatusCode)
	}

	resp.Body.Close()

	// Get
	resp = mustDo(t, http.MethodGet, base+"/api/v1/namespaces/demo", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get status: got %d, want 200", resp.StatusCode)
	}

	got := decodeNamespace(t, resp.Body)
	if got.Name != "demo" {
		t.Fatalf("name: got %q, want demo", got.Name)
	}

	if got.UID == "" {
		t.Fatal("UID should be auto-populated")
	}

	// List: should include the three implicit namespaces plus "demo".
	resp = mustDo(t, http.MethodGet, base+"/api/v1/namespaces", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list status: got %d, want 200", resp.StatusCode)
	}

	var list corev1.NamespaceList
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatalf("decode list: %v", err)
	}

	resp.Body.Close()

	wantNames := map[string]bool{"default": true, "kube-system": true, "kube-public": true, "demo": true}
	for _, item := range list.Items {
		delete(wantNames, item.Name)
	}

	if len(wantNames) > 0 {
		t.Fatalf("missing namespaces in list: %v", wantNames)
	}

	// Delete
	resp = mustDo(t, http.MethodDelete, base+"/api/v1/namespaces/demo", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete status: got %d, want 200", resp.StatusCode)
	}

	resp.Body.Close()

	// Get after delete → 404.
	resp = mustDo(t, http.MethodGet, base+"/api/v1/namespaces/demo", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("get-after-delete status: got %d, want 404", resp.StatusCode)
	}

	resp.Body.Close()
}

// The NamespaceLifecycle admission controller refuses to delete the three
// system namespaces: 403 Forbidden, and they stay.
func TestNamespace_SystemNamespacesMayNotBeDeleted(t *testing.T) {
	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterCluster()
	ts := httptest.NewServer(k8sserver.New(api))

	t.Cleanup(ts.Close)

	base := ts.URL + "/k8s/" + uid

	for _, name := range []string{"default", "kube-system", "kube-public"} {
		resp := mustDo(t, http.MethodDelete, base+"/api/v1/namespaces/"+name, nil)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("delete %s: got %d (%s), want 403", name, resp.StatusCode, body)
		}

		if !strings.Contains(string(body), "this namespace may not be deleted") {
			t.Fatalf("delete %s: body %s, want the refusal message", name, body)
		}

		resp = mustDo(t, http.MethodGet, base+"/api/v1/namespaces/"+name, nil)
		resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("get %s after refused delete: got %d, want 200", name, resp.StatusCode)
		}
	}
}

func TestConfigMap_LifecycleInNamespace(t *testing.T) {
	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterCluster()
	ts := httptest.NewServer(k8sserver.New(api))

	t.Cleanup(ts.Close)

	base := ts.URL + "/k8s/" + uid

	// A namespace of its own: the system namespaces may not be deleted, and
	// this test deletes its namespace at the end.
	nsBody, _ := json.Marshal(&corev1.Namespace{
		TypeMeta:   metav1.TypeMeta{Kind: "Namespace", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{Name: "demo"},
	})

	resp := mustDo(t, http.MethodPost, base+"/api/v1/namespaces", nsBody)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create namespace status: got %d, want 201", resp.StatusCode)
	}

	resp.Body.Close()

	cm := &corev1.ConfigMap{
		TypeMeta:   metav1.TypeMeta{Kind: "ConfigMap", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{Name: "settings"},
		Data:       map[string]string{"log_level": "debug"},
	}
	body, _ := json.Marshal(cm)

	resp = mustDo(t, http.MethodPost, base+"/api/v1/namespaces/demo/configmaps", body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create status: got %d, want 201", resp.StatusCode)
	}

	resp.Body.Close()

	// Patch with merge-patch+json
	patch := []byte(`{"data":{"log_level":"info","new_key":"value"}}`)
	req, _ := http.NewRequest(http.MethodPatch, base+"/api/v1/namespaces/demo/configmaps/settings", bytes.NewReader(patch))
	req.Header.Set("Content-Type", "application/merge-patch+json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("patch: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch status: got %d, want 200", resp.StatusCode)
	}

	patched := decodeConfigMap(t, resp.Body)
	if patched.Data["log_level"] != "info" {
		t.Fatalf("log_level after patch: got %q, want info", patched.Data["log_level"])
	}

	if patched.Data["new_key"] != "value" {
		t.Fatalf("new_key after patch: missing")
	}

	// Cascading delete on namespace removes the configmap.
	resp = mustDo(t, http.MethodDelete, base+"/api/v1/namespaces/demo", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete-namespace status: got %d, want 200", resp.StatusCode)
	}

	resp.Body.Close()

	resp = mustDo(t, http.MethodGet, base+"/api/v1/namespaces/demo/configmaps/settings", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("get configmap after ns delete: got %d, want 404", resp.StatusCode)
	}

	resp.Body.Close()
}

func TestRenderKubeconfig_HasExpectedFields(t *testing.T) {
	got := string(kubernetes.RenderKubeconfig("http://127.0.0.1:1234", "abc123", "my-cluster", "cluster-token", "Y2x1c3Rlci1jYQ=="))

	for _, want := range []string{
		"server: http://127.0.0.1:1234/k8s/abc123",
		// The kubeconfig carries the CA the data plane is served with (parity
		// with EKS/GKE) so the HTTPS serve endpoint validates.
		"certificate-authority-data: Y2x1c3Rlci1jYQ==",
		"token: cluster-token",
		"current-context: my-cluster",
		"cluster: my-cluster",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("kubeconfig missing %q\n\n%s", want, got)
		}
	}

	if strings.Contains(got, "insecure-skip-tls-verify") {
		t.Fatalf("kubeconfig should no longer skip TLS verification:\n\n%s", got)
	}
}

// mustDo issues an HTTP request and fatally fails the test on transport error.
func mustDo(t *testing.T, method, url string, body []byte) *http.Response {
	t.Helper()

	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}

	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}

	return resp
}

func decodeNamespace(t *testing.T, body io.ReadCloser) corev1.Namespace {
	t.Helper()

	defer body.Close()

	var ns corev1.Namespace
	if err := json.NewDecoder(body).Decode(&ns); err != nil {
		t.Fatalf("decode namespace: %v", err)
	}

	return ns
}

func decodeConfigMap(t *testing.T, body io.ReadCloser) corev1.ConfigMap {
	t.Helper()

	defer body.Close()

	var cm corev1.ConfigMap
	if err := json.NewDecoder(body).Decode(&cm); err != nil {
		t.Fatalf("decode configmap: %v", err)
	}

	return cm
}

func TestAPIServer_SetGetBaseURL(t *testing.T) {
	api := kubernetes.NewAPIServer()

	if api.BaseURL() != "" {
		t.Fatalf("default BaseURL: got %q, want empty", api.BaseURL())
	}

	api.SetBaseURL("http://example.test")

	if got := api.BaseURL(); got != "http://example.test" {
		t.Fatalf("after SetBaseURL: got %q", got)
	}
}

// assertRVGreater asserts that a resourceVersion advanced: both parse as
// integers and got > prev. The data plane uses one cluster-wide monotonic
// resourceVersion counter, so an object's RV after a write is a fresh, larger
// value (not a per-object "1"->"2"), and a later list's RV is >= every item's.
func assertRVGreater(t *testing.T, got, prev string) {
	t.Helper()

	g, err := strconv.Atoi(got)
	if err != nil {
		t.Fatalf("resourceVersion %q is not an integer: %v", got, err)
	}

	p, err := strconv.Atoi(prev)
	if err != nil {
		t.Fatalf("prior resourceVersion %q is not an integer: %v", prev, err)
	}

	if g <= p {
		t.Fatalf("resourceVersion did not advance: got %d, prev %d", g, p)
	}
}

// newFixture spins up an APIServer with one registered cluster and returns
// the test URL prefix for that cluster.
func newFixture(t *testing.T) (string, func()) {
	t.Helper()

	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterCluster()
	ts := httptest.NewServer(k8sserver.New(api))
	api.SetBaseURL(ts.URL)

	return ts.URL + "/k8s/" + uid, ts.Close
}

// do issues a request and returns the response; fails the test on transport
// error.
func do(t *testing.T, method, url string, body []byte) *http.Response {
	t.Helper()

	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}

	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}

	return resp
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()

	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	return b
}

func mustDecode(t *testing.T, body io.ReadCloser, v any) {
	t.Helper()

	defer body.Close()

	if err := json.NewDecoder(body).Decode(v); err != nil {
		t.Fatalf("decode: %v", err)
	}
}
