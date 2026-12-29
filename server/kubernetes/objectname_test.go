package kubernetes_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	nameMismatchMsg      = "does not match the name on the URL"
	namespaceMismatchMsg = "the namespace of the provided object does not match the namespace sent on the request"
)

func expect400(t *testing.T, resp *http.Response, want, what string) {
	t.Helper()

	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), want) {
		t.Fatalf("%s: got %d %s, want 400 containing %q", what, resp.StatusCode, body, want)
	}
}

func cmBody(name, namespace string) map[string]any {
	meta := map[string]any{"name": name}
	if namespace != "" {
		meta["namespace"] = namespace
	}

	return map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": meta, "data": map[string]any{"k": "v"}}
}

// TestURLIdentity_Apply: a server-side apply body naming another object or
// namespace is rejected, for a missing target (create) and an existing one.
func TestURLIdentity_Apply(t *testing.T) {
	base, done := newFixture(t)
	defer done()

	podURL := base + "/api/v1/namespaces/default/pods/x1"

	other := ssaPod("init")
	other["metadata"].(map[string]any)["name"] = "other"
	expect400(t, apply(t, podURL, "kubectl", false, other), nameMismatchMsg, "apply-create Pod with another name")

	wrongNS := ssaPod("init")
	wrongNS["metadata"].(map[string]any)["name"] = "x1"
	wrongNS["metadata"].(map[string]any)["namespace"] = "kube-system"
	expect400(t, apply(t, podURL, "kubectl", false, wrongNS), namespaceMismatchMsg, "apply-create Pod in another namespace")

	if g := do(t, http.MethodGet, podURL, nil); g.StatusCode != http.StatusNotFound {
		g.Body.Close()
		t.Fatalf("rejected apply still created the Pod: GET %d", g.StatusCode)
	} else {
		g.Body.Close()
	}

	// Existing object, registry kind.
	npURL := base + "/apis/networking.k8s.io/v1/namespaces/default/networkpolicies/np"
	np := func(name string) map[string]any {
		return map[string]any{
			"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy",
			"metadata": map[string]any{"name": name},
			"spec":     map[string]any{"podSelector": map[string]any{}},
		}
	}

	created := apply(t, npURL, "kubectl", false, np("np"))
	created.Body.Close()

	if created.StatusCode != http.StatusCreated && created.StatusCode != http.StatusOK {
		t.Fatalf("apply-create NetworkPolicy: got %d", created.StatusCode)
	}

	expect400(t, apply(t, npURL, "kubectl", false, np("renamed")), nameMismatchMsg, "apply to existing NetworkPolicy with another name")
}

// TestURLIdentity_CreateNamespace: a POST body in another namespace is
// rejected; one that repeats the URL namespace is accepted.
func TestURLIdentity_CreateNamespace(t *testing.T) {
	base, done := newFixture(t)
	defer done()

	cmColl := base + "/api/v1/namespaces/default/configmaps"
	expect400(t, do(t, http.MethodPost, cmColl, mustJSON(t, cmBody("a", "kube-system"))),
		namespaceMismatchMsg, "POST ConfigMap in another namespace")

	ok := do(t, http.MethodPost, cmColl, mustJSON(t, cmBody("a", "default")))
	ok.Body.Close()

	if ok.StatusCode != http.StatusCreated {
		t.Fatalf("POST ConfigMap repeating the URL namespace: got %d, want 201", ok.StatusCode)
	}

	npColl := base + "/apis/networking.k8s.io/v1/namespaces/default/networkpolicies"
	np := map[string]any{
		"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy",
		"metadata": map[string]any{"name": "np", "namespace": "kube-system"},
		"spec":     map[string]any{"podSelector": map[string]any{}},
	}
	expect400(t, do(t, http.MethodPost, npColl, mustJSON(t, np)), namespaceMismatchMsg, "POST NetworkPolicy in another namespace")
}

// TestURLIdentity_Update: a PUT body must carry the URL's name.
func TestURLIdentity_Update(t *testing.T) {
	base, done := newFixture(t)
	defer done()

	cmColl := base + "/api/v1/namespaces/default/configmaps"
	c := do(t, http.MethodPost, cmColl, mustJSON(t, cmBody("a", "")))
	c.Body.Close()

	expect400(t, do(t, http.MethodPut, cmColl+"/a", mustJSON(t, cmBody("b", ""))), nameMismatchMsg, "PUT ConfigMap renamed")
	expect400(t, do(t, http.MethodPut, cmColl+"/a", mustJSON(t, cmBody("", ""))), nameMismatchMsg, "PUT ConfigMap without a name")
	expect400(t, do(t, http.MethodPut, cmColl+"/a", mustJSON(t, cmBody("a", "kube-system"))),
		namespaceMismatchMsg, "PUT ConfigMap in another namespace")

	ok := do(t, http.MethodPut, cmColl+"/a", mustJSON(t, cmBody("a", "default")))
	ok.Body.Close()

	if ok.StatusCode != http.StatusOK {
		t.Fatalf("PUT ConfigMap with matching identity: got %d, want 200", ok.StatusCode)
	}

	depColl := base + "/apis/apps/v1/namespaces/default/deployments"
	dep := makeDeployment("web", 1)
	d := do(t, http.MethodPost, depColl, mustJSON(t, dep))
	d.Body.Close()

	dep.Name = "other"
	expect400(t, do(t, http.MethodPut, depColl+"/web", mustJSON(t, dep)), nameMismatchMsg, "PUT Deployment renamed")
}

func patchMerge(t *testing.T, url, body string) *http.Response {
	t.Helper()

	req, err := http.NewRequest(http.MethodPatch, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new patch request: %v", err)
	}

	req.Header.Set("Content-Type", "application/merge-patch+json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("patch: %v", err)
	}

	return resp
}

// TestURLIdentity_PatchSubresourcesPDB: a patch cannot rename or move an
// object, and /status, /scale and PodDisruptionBudget writes check identity too.
func TestURLIdentity_PatchSubresourcesPDB(t *testing.T) {
	base, done := newFixture(t)
	defer done()

	cmColl := base + "/api/v1/namespaces/default/configmaps"
	c := do(t, http.MethodPost, cmColl, mustJSON(t, cmBody("a", "")))
	c.Body.Close()

	expect400(t, patchMerge(t, cmColl+"/a", `{"metadata":{"name":"b"}}`), nameMismatchMsg, "merge patch renaming a ConfigMap")
	expect400(t, patchMerge(t, cmColl+"/a", `{"metadata":{"namespace":"kube-system"}}`),
		namespaceMismatchMsg, "merge patch moving a ConfigMap")

	np := map[string]any{
		"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy",
		"metadata": map[string]any{"name": "np"},
		"spec":     map[string]any{"podSelector": map[string]any{}},
	}
	npColl := base + "/apis/networking.k8s.io/v1/namespaces/default/networkpolicies"
	n := do(t, http.MethodPost, npColl, mustJSON(t, np))
	n.Body.Close()

	expect400(t, patchMerge(t, npColl+"/np", `{"metadata":{"name":"other"}}`), nameMismatchMsg, "merge patch renaming a NetworkPolicy")

	depColl := base + "/apis/apps/v1/namespaces/default/deployments"
	d := do(t, http.MethodPost, depColl, mustJSON(t, makeDeployment("web", 1)))
	d.Body.Close()

	scale := map[string]any{
		"apiVersion": "autoscaling/v1", "kind": "Scale",
		"metadata": map[string]any{"name": "other"}, "spec": map[string]any{"replicas": 2},
	}
	expect400(t, do(t, http.MethodPut, depColl+"/web/scale", mustJSON(t, scale)), nameMismatchMsg, "PUT scale with another name")

	other := makeDeployment("other", 1)
	expect400(t, do(t, http.MethodPut, depColl+"/web/status", mustJSON(t, other)), nameMismatchMsg, "PUT status with another name")

	pdbColl := base + "/apis/policy/v1/namespaces/default/poddisruptionbudgets"
	pdb := func(name, namespace string) map[string]any {
		meta := map[string]any{"name": name}
		if namespace != "" {
			meta["namespace"] = namespace
		}

		return map[string]any{
			"apiVersion": "policy/v1", "kind": "PodDisruptionBudget", "metadata": meta,
			"spec": map[string]any{"minAvailable": 1, "selector": map[string]any{"matchLabels": map[string]any{"app": "web"}}},
		}
	}

	expect400(t, do(t, http.MethodPost, pdbColl, mustJSON(t, pdb("p", "kube-system"))), namespaceMismatchMsg, "POST PDB in another namespace")

	p := do(t, http.MethodPost, pdbColl, mustJSON(t, pdb("p", "")))
	p.Body.Close()

	expect400(t, do(t, http.MethodPut, pdbColl+"/p", mustJSON(t, pdb("q", ""))), nameMismatchMsg, "PUT PDB renamed")
}

func makeDeployment(name string, replicas int32) *appsv1.Deployment {
	return &appsv1.Deployment{
		TypeMeta:   metav1.TypeMeta{Kind: "Deployment", APIVersion: "apps/v1"},
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": name}},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{Name: "main", Image: "nginx:1.27"}},
				},
			},
		},
	}
}
