package serverkit

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
)

// newK8sPersistApp builds an admin-enabled, persisting App with the shared
// Kubernetes data plane wired (a k8s backend) and a ticker that never fires
// during the test.
func newK8sPersistApp(t *testing.T, stateFile string) *App {
	t.Helper()

	return newTestApp(t, Config{
		Providers:       []string{"aws"},
		Host:            "127.0.0.1",
		Ports:           map[string]string{"aws": "0"},
		K8sPort:         "0",
		Admin:           true,
		Persist:         true,
		StateFile:       stateFile,
		PersistStrategy: StrategyScheduled,
		PersistInterval: time.Hour,
		Out:             io.Discard,
	})
}

const parityPodBody = `{"apiVersion":"v1","kind":"Pod",` +
	`"metadata":{"name":"parity-pod","namespace":"default"},` +
	`"spec":{"containers":[{"name":"c","image":"nginx"}]}}`

// seedK8sCluster registers a cluster on the app's data plane and creates one Pod
// in it through the real HTTP surface (public API only), returning the UID.
func seedK8sCluster(t *testing.T, app *App) string {
	t.Helper()

	if app.k8s == nil {
		t.Fatal("precondition: k8s data plane not wired")
	}

	uid, _ := app.k8s.RegisterCluster()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost,
		"/k8s/"+uid+"/api/v1/namespaces/default/pods", strings.NewReader(parityPodBody))
	k8sserver.New(app.k8s).ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("create pod via data plane = %d, want 201: %s", rec.Code, rec.Body.String())
	}

	return uid
}

// TestK8sRestoreRoundTripThroughApp proves the full serverkit wiring: a snapshot
// captured from one App's data plane, restored into a fresh App via the admin
// restore path, reinstates the cluster under the SAME UID with its Pod intact,
// so a restored kubeconfig's /k8s/<uid> endpoint still answers.
func TestK8sRestoreRoundTripThroughApp(t *testing.T) {
	src := newK8sPersistApp(t, filepath.Join(t.TempDir(), "src.json"))
	uid := seedK8sCluster(t, src)

	snapBytes, err := bundleOf(src)
	if err != nil {
		t.Fatalf("src.snapshot: %v", err)
	}

	dst := newK8sPersistApp(t, filepath.Join(t.TempDir(), "dst.json"))
	if _, err := dst.restore(bytes.NewReader(snapBytes)); err != nil {
		t.Fatalf("dst.restore: %v", err)
	}

	// The restored /k8s/<uid> endpoint must still serve the persisted pod.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet,
		"/k8s/"+uid+"/api/v1/namespaces/default/pods/parity-pod", nil)
	k8sserver.New(dst.k8s).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET restored pod = %d, want 200 (restored kubeconfig endpoint broke): %s",
			rec.Code, rec.Body.String())
	}
}

// TestOCMRestoreRoundTripThroughApp proves a ROSA (OCM) cluster survives a
// snapshot/restore: after the restore, Describe still finds the cluster under
// the same id with the same api.url, and that URL still reaches its OpenShift
// data plane. Before OCM was persisted, only the data plane came back and
// Describe returned 404.
func TestOCMRestoreRoundTripThroughApp(t *testing.T) {
	src := newK8sPersistApp(t, filepath.Join(t.TempDir(), "src.json"))

	rec := httptest.NewRecorder()
	src.backends["aws"].ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/clusters_mgmt/v1/clusters", strings.NewReader(`{"name":"rosa1"}`)))

	if rec.Code != http.StatusCreated {
		t.Fatalf("create OCM cluster = %d, want 201: %s", rec.Code, rec.Body.String())
	}

	var created struct {
		ID  string `json:"id"`
		API struct {
			URL string `json:"url"`
		} `json:"api"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("decode create response: %v: %s", err, rec.Body.String())
	}

	snapBytes, err := bundleOf(src)
	if err != nil {
		t.Fatalf("src.snapshot: %v", err)
	}

	dst := newK8sPersistApp(t, filepath.Join(t.TempDir(), "dst.json"))
	if _, err := dst.restore(bytes.NewReader(snapBytes)); err != nil {
		t.Fatalf("dst.restore: %v", err)
	}

	rec = httptest.NewRecorder()
	dst.backends["aws"].ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"/api/clusters_mgmt/v1/clusters/"+created.ID, nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("describe restored OCM cluster = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	if !strings.Contains(rec.Body.String(), created.API.URL) {
		t.Fatalf("restored cluster api.url changed, want %s in %s", created.API.URL, rec.Body.String())
	}

	_, uid, ok := strings.Cut(created.API.URL, "/k8s/")
	if !ok {
		t.Fatalf("api.url %q does not point at the data plane", created.API.URL)
	}

	rec = httptest.NewRecorder()
	k8sserver.New(dst.k8s).ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"/k8s/"+uid+"/apis/config.openshift.io/v1/clusterversions/version", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("restored ROSA data plane clusterversion = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// A cluster created after the restore must not reuse the restored id.
	rec = httptest.NewRecorder()
	dst.backends["aws"].ServeHTTP(rec, httptest.NewRequest(http.MethodPost,
		"/api/clusters_mgmt/v1/clusters", strings.NewReader(`{"name":"rosa2"}`)))

	if rec.Code != http.StatusCreated || strings.Contains(rec.Body.String(), `"id":"`+created.ID+`"`) {
		t.Fatalf("create after restore = %d, must be 201 with a new id (restored id %s): %s",
			rec.Code, created.ID, rec.Body.String())
	}
}

// TestOCIWithoutKubernetes: with no Kubernetes listener the OCI port serves no
// data plane, so a /k8s/ path is an unknown path and not a call on a nil engine.
func TestOCIWithoutKubernetes(t *testing.T) {
	app := newTestApp(t, Config{
		Providers: []string{"oci"},
		Host:      "127.0.0.1",
		Ports:     map[string]string{"oci": "0"},
		Out:       io.Discard,
	})

	if app.k8s != nil {
		t.Fatal("precondition: the k8s data plane is wired")
	}

	rec := httptest.NewRecorder()
	app.backends["oci"].ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/k8s/none/api/v1/namespaces", http.NoBody))

	if body := rec.Body.String(); rec.Code == http.StatusOK || strings.Contains(body, `"kind":"Status"`) {
		t.Errorf("GET /k8s/ on the OCI port = %d %s, want OCI's unknown-path answer", rec.Code, body)
	}
}
