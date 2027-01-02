//go:build kubectl

// This file is gated behind the "kubectl" build tag, so it never runs as
// part of the normal `go test ./...` gate: it needs a real kubectl binary
// on PATH and is meant to be run explicitly:
//
//	go test -tags kubectl ./server/kubernetes/... -run TestKubectlSmoke -v
//
// CI runs it in the other Real-user leg (step "kubectl and oc") with
// CLOUDEMU_REQUIRE_TOOLS=kubectl,oc, so a missing kubectl fails the leg
// instead of skipping; elsewhere a missing kubectl skips with
// servetest-skip(tool-missing).
//
// COVERAGE: the emulator here is served over plain HTTP via httptest.NewServer
// (no TLS), so this test drives real kubectl against it directly: discovery
// negotiation (kubectl refuses to proceed without a working /api, /apis,
// /version, and OpenAPI, all exercised implicitly by every command below),
// `kubectl get namespaces`, `kubectl explain`, and a create+read round trip via `kubectl apply
// -f` / `kubectl get deploy` (client-side apply: GET, then POST-if-missing or
// PATCH-if-present, going through the same createDeployment/patchDeployment
// handlers the Go-client tests cover).
//
// NOT COVERED: TLS/certificate trust (the SDK-compat `serve` entrypoint's
// kubeconfigs point at an HTTPS endpoint backed by internal/k8spki; this
// harness uses a plain-HTTP kubeconfig instead, since kubectl doesn't need
// TLS to talk to a plain httptest server); ?watch=true streaming; and
// RBAC/NetworkPolicy evaluation (covered by rbac_test.go / networkpolicy_test.go).
package kubernetes_test

import (
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
)

func TestKubectlSmoke(t *testing.T) {
	kubectlPath := servetest.RequireTool(t, "kubectl")

	api := k8s.NewAPIServer()
	ts := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(ts.Close)
	api.SetBaseURL(ts.URL)

	uid, _ := api.RegisterCluster()

	kubeconfig := writeSmokeKubeconfig(t, ts.URL, uid)

	runKubectl(t, kubectlPath, kubeconfig, "version", "--client")
	runKubectl(t, kubectlPath, kubeconfig, "get", "namespaces")

	manifest := writeSmokeDeploymentManifest(t)
	runKubectl(t, kubectlPath, kubeconfig, "apply", "-f", manifest)
	runKubectl(t, kubectlPath, kubeconfig, "get", "deploy", "-n", "default")

	all := kubectlOut(t, kubectlPath, kubeconfig, "get", "all", "-n", "default")
	for _, want := range []string{"deployment.apps/smoke", "replicaset.apps/smoke-", "pod/smoke-"} {
		if !strings.Contains(all, want) {
			t.Errorf("get all has no %s:\n%s", want, all)
		}
	}

	runKubectl(t, kubectlPath, kubeconfig, "explain", "deployment")
}

// writeSmokeKubeconfig writes a minimal kubeconfig pointing at the emulator's
// plain-HTTP test server. No certificate-authority-data is needed since
// there's no TLS handshake to validate.
func writeSmokeKubeconfig(t *testing.T, baseURL, uid string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "kubeconfig.yaml")
	yaml := "apiVersion: v1\n" +
		"kind: Config\n" +
		"clusters:\n" +
		"- name: cloudemu\n" +
		"  cluster:\n" +
		"    server: " + baseURL + "/k8s/" + uid + "\n" +
		"users:\n" +
		"- name: cloudemu\n" +
		"  user:\n" +
		"    token: smoke-token\n" +
		"contexts:\n" +
		"- name: cloudemu\n" +
		"  context:\n" +
		"    cluster: cloudemu\n" +
		"    user: cloudemu\n" +
		"    namespace: default\n" +
		"current-context: cloudemu\n"

	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatalf("write kubeconfig: %v", err)
	}

	return path
}

// writeSmokeDeploymentManifest writes a minimal Deployment manifest for
// `kubectl apply -f`.
func writeSmokeDeploymentManifest(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "deploy.yaml")
	manifest := `apiVersion: apps/v1
kind: Deployment
metadata:
  name: smoke
  namespace: default
spec:
  replicas: 1
  selector:
    matchLabels:
      app: smoke
  template:
    metadata:
      labels:
        app: smoke
    spec:
      containers:
      - name: smoke
        image: nginx:latest
`

	if err := os.WriteFile(path, []byte(manifest), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	return path
}

// runKubectl runs kubectl with --kubeconfig plus args, failing the test with
// combined output on error.
func runKubectl(t *testing.T, kubectlPath, kubeconfig string, args ...string) {
	t.Helper()

	cmdArgs := append([]string{"--kubeconfig=" + kubeconfig}, args...)

	out, err := exec.Command(kubectlPath, cmdArgs...).CombinedOutput()
	if err != nil {
		t.Fatalf("kubectl %v: %v\n%s", args, err, out)
	}
}

// TestKubectlServerSideApply drives real kubectl through server-side apply
// against a temporary in-memory cluster: apply-create on a fresh cluster, a
// field-ownership conflict resolved with --force-conflicts, and a
// finalizer-gated delete that completes when the finalizer is dropped.
func TestKubectlServerSideApply(t *testing.T) {
	kubectlPath := servetest.RequireTool(t, "kubectl")

	api := k8s.NewAPIServer()
	ts := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(ts.Close)
	api.SetBaseURL(ts.URL)

	uid, _ := api.RegisterCluster()
	kc := writeSmokeKubeconfig(t, ts.URL, uid)

	// 1. Server-side apply-create: apply a ConfigMap that does not exist yet.
	settingsBlue := writeManifest(t, `apiVersion: v1
kind: ConfigMap
metadata:
  name: settings
  namespace: default
data:
  color: blue
`)
	runKubectl(t, kubectlPath, kc, "apply", "--server-side", "--field-manager=alice", "-f", settingsBlue)

	if got := kubectlOut(t, kubectlPath, kc, "get", "configmap", "settings",
		"-o", "jsonpath={.data.color}"); got != "blue" {
		t.Fatalf("apply-create: data.color=%q, want blue", got)
	}

	// 2. Field ownership + conflict: bob changing alice's owned field must fail,
	//    and --force-conflicts must win.
	settingsRed := writeManifest(t, `apiVersion: v1
kind: ConfigMap
metadata:
  name: settings
  namespace: default
data:
  color: red
`)
	if _, err := kubectlRaw(kubectlPath, kc, "apply", "--server-side",
		"--field-manager=bob", "-f", settingsRed); err == nil {
		t.Fatal("expected bob's conflicting server-side apply to fail, but it succeeded")
	}

	runKubectl(t, kubectlPath, kc, "apply", "--server-side",
		"--field-manager=bob", "--force-conflicts", "-f", settingsRed)

	if got := kubectlOut(t, kubectlPath, kc, "get", "configmap", "settings",
		"-o", "jsonpath={.data.color}"); got != "red" {
		t.Fatalf("forced apply: data.color=%q, want red", got)
	}

	// 3. Finalizers: a ConfigMap with a finalizer must go Terminating on delete
	//    (not hard-deleted), and dropping the finalizer completes the delete.
	guarded := writeManifest(t, `apiVersion: v1
kind: ConfigMap
metadata:
  name: guarded
  namespace: default
  finalizers:
  - cloudemu.dev/hold
data:
  k: v
`)
	runKubectl(t, kubectlPath, kc, "apply", "--server-side", "--field-manager=alice", "-f", guarded)
	runKubectl(t, kubectlPath, kc, "delete", "configmap", "guarded", "--wait=false")

	if got := kubectlOut(t, kubectlPath, kc, "get", "configmap", "guarded",
		"-o", "jsonpath={.metadata.deletionTimestamp}"); got == "" {
		t.Fatal("finalizer-gated delete: deletionTimestamp is empty; object was hard-deleted")
	}

	runKubectl(t, kubectlPath, kc, "patch", "configmap", "guarded",
		"--type=merge", "-p", `{"metadata":{"finalizers":[]}}`)

	if _, err := kubectlRaw(kubectlPath, kc, "get", "configmap", "guarded"); err == nil {
		t.Fatal("expected NotFound after draining the finalizer, but the object still exists")
	}
}

// writeManifest writes a manifest to a temp file and returns its path.
func writeManifest(t *testing.T, body string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "manifest.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	return path
}

// kubectlOut runs kubectl and returns trimmed combined output, failing on error.
func kubectlOut(t *testing.T, kubectlPath, kubeconfig string, args ...string) string {
	t.Helper()

	out, err := kubectlRaw(kubectlPath, kubeconfig, args...)
	if err != nil {
		t.Fatalf("kubectl %v: %v\n%s", args, err, out)
	}

	return strings.TrimSpace(out)
}

// kubectlRaw runs kubectl with the kubeconfig and returns combined output and
// error without failing the test, for cases that expect a non-zero exit.
func kubectlRaw(kubectlPath, kubeconfig string, args ...string) (string, error) {
	cmdArgs := append([]string{"--kubeconfig=" + kubeconfig}, args...)
	out, err := exec.Command(kubectlPath, cmdArgs...).CombinedOutput()

	return string(out), err
}

func TestKubectlControllerRevisionRollback(t *testing.T) {
	tool := servetest.RequireTool(t, "kubectl")
	api := k8s.NewAPIServer()
	ts := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(ts.Close)
	api.SetBaseURL(ts.URL)
	uid, _ := api.RegisterCluster()
	cfg := writeSmokeKubeconfig(t, ts.URL, uid)

	for _, kind := range []string{"StatefulSet", "DaemonSet"} {
		t.Run(kind, func(t *testing.T) {
			name := strings.ToLower(kind)
			resource := name + "/" + name
			manifest := writeManifest(t, fmt.Sprintf(`apiVersion: apps/v1
kind: %s
metadata:
  name: %s
spec:
  selector:
    matchLabels:
      app: %s
  template:
    metadata:
      labels:
        app: %s
    spec:
      containers:
      - name: app
        image: nginx
`, kind, name, name, name))
			runKubectl(t, tool, cfg, "create", "--validate=false", "-f", manifest)
			runKubectl(t, tool, cfg, "set", "image", resource, "app=nginx:alpine")
			history := kubectlOut(t, tool, cfg, "rollout", "history", resource)
			if !strings.Contains(history, "\n1 ") || !strings.Contains(history, "\n2 ") {
				t.Fatalf("expected both revisions in %q", history)
			}
			runKubectl(t, tool, cfg, "rollout", "undo", resource)
			if got := kubectlOut(t, tool, cfg, "get", resource, "-o", "jsonpath={.spec.template.spec.containers[0].image}"); got != "nginx" {
				t.Fatalf("image after undo: %q", got)
			}
		})
	}
}
