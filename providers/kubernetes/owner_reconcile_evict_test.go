// Regression tests for #1790: when an owned Pod is removed (NoExecute taint
// eviction or a direct delete), its owner must replace it at once, and the
// Deployment status must show the replacement rather than the stale ready count.

package kubernetes_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

// livePods returns the pods in the default namespace that are not terminating.
func livePods(t *testing.T, base string) []corev1.Pod {
	t.Helper()

	var out []corev1.Pod

	for _, p := range listDeploymentPods(t, base).Items {
		if p.DeletionTimestamp == nil {
			out = append(out, p)
		}
	}

	return out
}

func deletePodByName(t *testing.T, base, name string) {
	t.Helper()

	resp := do(t, http.MethodDelete, base+"/api/v1/namespaces/default/pods/"+name, nil)
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete pod %s: status %d", name, resp.StatusCode)
	}
}

func TestOwnerReconcile_EvictedDeploymentPodIsReplaced(t *testing.T) {
	f := newEvictFixture(t, false)

	resp := do(t, http.MethodPost, f.base+"/apis/apps/v1/namespaces/default/deployments",
		mustJSON(t, makeDeployment("web", 1)))
	resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create deployment: status %d", resp.StatusCode)
	}

	before := listDeploymentPods(t, f.base)
	if len(before.Items) != 1 {
		t.Fatalf("initial pods = %d, want 1", len(before.Items))
	}

	old := before.Items[0]
	tainted := old.Spec.NodeName

	patchJSON(t, f.base+"/api/v1/nodes/"+tainted,
		map[string]any{"spec": map[string]any{"taints": []any{noExec("dedicated", "x")}}})

	after := listDeploymentPods(t, f.base)

	var replacements []corev1.Pod

	for _, p := range after.Items {
		if p.Name != old.Name && p.DeletionTimestamp == nil && p.Spec.NodeName != "" && p.Spec.NodeName != tainted {
			replacements = append(replacements, p)
		}
	}

	if len(replacements) != 1 {
		t.Fatalf("replacement pods off tainted node %s = %d, want 1", tainted, len(replacements))
	}

	resp = do(t, http.MethodGet, f.base+"/apis/apps/v1/namespaces/default/deployments/web", nil)

	var got appsv1.Deployment
	mustDecode(t, resp.Body, &got)

	if got.Status.ReadyReplicas != 1 || got.Status.AvailableReplicas != 1 {
		t.Fatalf("deployment ready/available = %d/%d, want 1/1",
			got.Status.ReadyReplicas, got.Status.AvailableReplicas)
	}
}

// A direct delete (kubectl delete pod) of a Deployment pod is replaced at once.
func TestOwnerReconcile_DirectDeleteDeploymentPodIsReplaced(t *testing.T) {
	f := newEvictFixture(t, false)

	resp := do(t, http.MethodPost, f.base+"/apis/apps/v1/namespaces/default/deployments",
		mustJSON(t, makeDeployment("web", 1)))
	resp.Body.Close()

	old := listDeploymentPods(t, f.base).Items[0]
	deletePodByName(t, f.base, old.Name)

	live := livePods(t, f.base)
	if len(live) != 1 || live[0].Name == old.Name || live[0].Spec.NodeName == "" {
		t.Fatalf("after delete: live pods = %d, want 1 new scheduled replacement", len(live))
	}

	resp = do(t, http.MethodGet, f.base+"/apis/apps/v1/namespaces/default/deployments/web", nil)

	var got appsv1.Deployment
	mustDecode(t, resp.Body, &got)

	if got.Status.ReadyReplicas != 1 {
		t.Fatalf("deployment ready = %d, want 1", got.Status.ReadyReplicas)
	}
}

// A direct delete of a StatefulSet pod recreates the pod under the same stable name.
func TestOwnerReconcile_DirectDeleteStatefulSetPodIsRecreated(t *testing.T) {
	f := newEvictFixture(t, false)

	resp := do(t, http.MethodPost, f.base+"/apis/apps/v1/namespaces/default/statefulsets",
		mustJSON(t, makeStatefulSet("db", 1, nil)))
	resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create statefulset: status %d", resp.StatusCode)
	}

	before := listDeploymentPods(t, f.base).Items[0]
	deletePodByName(t, f.base, "db-0")

	live := livePods(t, f.base)
	if len(live) != 1 || live[0].Name != "db-0" || live[0].UID == before.UID || live[0].Spec.NodeName == "" {
		t.Fatalf("after delete: live pods = %d, want db-0 recreated and scheduled", len(live))
	}
}

// A direct delete of a DaemonSet pod recreates a pod on the same node.
func TestOwnerReconcile_DirectDeleteDaemonSetPodIsRecreated(t *testing.T) {
	f := newEvictFixture(t, false)

	ds := mustJSON(t, map[string]any{
		"apiVersion": "apps/v1", "kind": "DaemonSet",
		"metadata": map[string]any{"name": "agent"},
		"spec": map[string]any{
			"selector": map[string]any{"matchLabels": map[string]any{"app": "agent"}},
			"template": map[string]any{
				"metadata": map[string]any{"labels": map[string]any{"app": "agent"}},
				"spec":     map[string]any{"containers": []any{map[string]any{"name": "c", "image": "agent"}}},
			},
		},
	})

	resp := do(t, http.MethodPost, f.base+"/apis/apps/v1/namespaces/default/daemonsets", ds)
	resp.Body.Close()

	before := livePods(t, f.base)
	if len(before) == 0 {
		t.Fatal("initial daemonset pods = 0, want at least one")
	}

	victim := before[0]
	deletePodByName(t, f.base, victim.Name)

	after := livePods(t, f.base)
	if len(after) != len(before) {
		t.Fatalf("after delete: daemonset pods = %d, want %d", len(after), len(before))
	}

	// DaemonSet Pods have deterministic per-node names, so the replacement shares
	// the victim's name; a new UID is what proves it was recreated.
	onNode := 0

	for _, p := range after {
		if p.Spec.NodeName == victim.Spec.NodeName && p.UID != victim.UID {
			onNode++
		}
	}

	if onNode != 1 {
		t.Fatalf("replacement pods on node %s = %d, want 1", victim.Spec.NodeName, onNode)
	}
}

// A Deployment already marked for deletion (pending finalizers) must not be
// repopulated when one of its pods is removed.
func TestOwnerReconcile_DeletingDeploymentIsNotRepopulated(t *testing.T) {
	f := newEvictFixture(t, false)

	dep := makeDeployment("web", 1)
	dep.Finalizers = []string{"example.com/protect"}

	resp := do(t, http.MethodPost, f.base+"/apis/apps/v1/namespaces/default/deployments", mustJSON(t, dep))
	resp.Body.Close()

	resp = do(t, http.MethodDelete, f.base+"/apis/apps/v1/namespaces/default/deployments/web", nil)
	resp.Body.Close()

	deletePodByName(t, f.base, listDeploymentPods(t, f.base).Items[0].Name)

	if live := livePods(t, f.base); len(live) != 0 {
		t.Fatalf("deleting deployment repopulated: live pods = %d, want 0", len(live))
	}
}

// A Pod with a finalizer is replaced as soon as it goes Terminating, not when the
// finalizer drains, and the drain itself does not leave the owner short.
func TestOwnerReconcile_FinalizerDrainPodIsReplaced(t *testing.T) {
	f := newEvictFixture(t, false)

	resp := do(t, http.MethodPost, f.base+"/apis/apps/v1/namespaces/default/deployments",
		mustJSON(t, makeDeployment("web", 1)))
	resp.Body.Close()

	old := listDeploymentPods(t, f.base).Items[0]
	podURL := f.base + "/api/v1/namespaces/default/pods/" + old.Name

	patchJSON(t, podURL, map[string]any{"metadata": map[string]any{"finalizers": []string{"example.com/hold"}}})
	deletePodByName(t, f.base, old.Name)

	if live := livePods(t, f.base); len(live) != 1 || live[0].Name == old.Name {
		t.Fatalf("while terminating: live pods = %d, want 1 new replacement", len(live))
	}

	patchJSON(t, podURL, map[string]any{"metadata": map[string]any{"finalizers": nil}})

	resp = do(t, http.MethodGet, podURL, nil)
	resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("drained pod status = %d, want 404", resp.StatusCode)
	}

	if live := livePods(t, f.base); len(live) != 1 || live[0].Name == old.Name {
		t.Fatalf("after drain: live pods = %d, want 1 replacement", len(live))
	}
}

// Under lifecycle progression a staged Terminating Pod is replaced at once, and
// the reap that finally removes it keeps the owner at its desired count.
func TestOwnerReconcile_LifecycleReapPodIsReplaced(t *testing.T) {
	f := newEvictFixture(t, true)

	resp := do(t, http.MethodPost, f.base+"/apis/apps/v1/namespaces/default/deployments",
		mustJSON(t, makeDeployment("web", 1)))
	resp.Body.Close()

	old := listDeploymentPods(t, f.base).Items[0]
	deletePodByName(t, f.base, old.Name)

	if live := livePods(t, f.base); len(live) != 1 || live[0].Name == old.Name {
		t.Fatalf("while staged terminating: live pods = %d, want 1 new replacement", len(live))
	}

	f.clock.Advance(2 * time.Second)
	f.api.TickAll(context.Background())

	if live := livePods(t, f.base); len(live) != 1 || live[0].Name == old.Name {
		t.Fatalf("after reap: live pods = %d, want 1 replacement", len(live))
	}
}

// kubectl drain uses the Eviction subresource, which must replace the Pod too.
func TestOwnerReconcile_EvictionSubresourceReplacesPod(t *testing.T) {
	f := newEvictFixture(t, false)

	resp := do(t, http.MethodPost, f.base+"/apis/apps/v1/namespaces/default/deployments",
		mustJSON(t, makeDeployment("web", 1)))
	resp.Body.Close()

	old := listDeploymentPods(t, f.base).Items[0]

	resp = do(t, http.MethodPost, f.base+"/api/v1/namespaces/default/pods/"+old.Name+"/eviction",
		mustJSON(t, map[string]any{
			"apiVersion": "policy/v1", "kind": "Eviction",
			"metadata": map[string]any{"name": old.Name, "namespace": "default"},
		}))
	resp.Body.Close()

	// The eviction subresource answers 201 Created, as the apiserver does, once the Pod is deleted.
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("evict pod: status %d", resp.StatusCode)
	}

	if live := livePods(t, f.base); len(live) != 1 || live[0].Name == old.Name {
		t.Fatalf("after eviction: live pods = %d, want 1 replacement", len(live))
	}
}

// A direct delete of a Deployment pod publishes exactly one MODIFIED event for
// the Deployment, so the owner is reconciled once per delete. The watch has no
// history, so it is opened (and its headers received, which means it is
// subscribed) before the delete.
func TestOwnerReconcile_DirectDeleteDeploymentEmitsOneModified(t *testing.T) {
	f := newEvictFixture(t, false)

	resp := do(t, http.MethodPost, f.base+"/apis/apps/v1/namespaces/default/deployments",
		mustJSON(t, makeDeployment("web", 3)))
	resp.Body.Close()

	deployURL := f.base + "/apis/apps/v1/namespaces/default/deployments"

	resp = do(t, http.MethodGet, deployURL, nil)
	list := decodeMap(t, resp.Body)
	resp.Body.Close()

	meta, _ := list["metadata"].(map[string]any)

	rv, _ := meta["resourceVersion"].(string)
	if rv == "" {
		t.Fatal("deployment list has no resourceVersion")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		deployURL+"?watch=true&resourceVersion="+rv, nil)
	if err != nil {
		t.Fatal(err)
	}

	watch, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("open deployment watch: %v", err)
	}
	defer watch.Body.Close()

	// Start reading before the delete so events are not lost when the
	// cancelled request closes its connection.
	read := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(watch.Body) // ends with the context error once cancelled
		read <- b
	}()

	deletePodByName(t, f.base, listDeploymentPods(t, f.base).Items[0].Name)

	// Give the stream time to flush whatever the delete published, then stop it.
	time.Sleep(300 * time.Millisecond)
	cancel()

	body := <-read

	if n := strings.Count(string(body), `"type":"MODIFIED"`); n != 1 {
		t.Fatalf("deployment MODIFIED events after one pod delete = %d, want 1", n)
	}
}

// makeStatefulSet builds a StatefulSet manifest with a single "data"
// volumeClaimTemplate. extraSpec is merged into spec (e.g. a
// persistentVolumeClaimRetentionPolicy).
func makeStatefulSet(name string, replicas int, extraSpec map[string]any) map[string]any {
	spec := map[string]any{
		"replicas":    int64(replicas),
		"serviceName": name,
		"selector":    map[string]any{"matchLabels": map[string]any{"app": name}},
		"template": map[string]any{
			"metadata": map[string]any{"labels": map[string]any{"app": name}},
			"spec": map[string]any{
				"containers": []any{map[string]any{"name": "c", "image": "nginx"}},
			},
		},
		"volumeClaimTemplates": []any{
			map[string]any{
				"metadata": map[string]any{"name": "data"},
				"spec": map[string]any{
					"accessModes": []any{"ReadWriteOnce"},
					"resources":   map[string]any{"requests": map[string]any{"storage": "1Gi"}},
				},
			},
		},
	}

	for k, v := range extraSpec {
		spec[k] = v
	}

	return map[string]any{
		"apiVersion": "apps/v1",
		"kind":       "StatefulSet",
		"metadata":   map[string]any{"name": name},
		"spec":       spec,
	}
}
