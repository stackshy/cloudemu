package kubernetes_test

import (
	"net/http"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

const depURL = "/apis/apps/v1/namespaces/default/deployments"

func putDeployment(t *testing.T, base string, dep *appsv1.Deployment) appsv1.Deployment {
	t.Helper()

	resp := do(t, http.MethodPut, base+depURL+"/"+dep.Name, mustJSON(t, dep))
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update deployment: got %d", resp.StatusCode)
	}

	var out appsv1.Deployment
	mustDecode(t, resp.Body, &out)

	return out
}

func createDeployment(t *testing.T, base string, dep *appsv1.Deployment) appsv1.Deployment {
	t.Helper()

	resp := do(t, http.MethodPost, base+depURL, mustJSON(t, dep))
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create deployment: got %d", resp.StatusCode)
	}

	var out appsv1.Deployment
	mustDecode(t, resp.Body, &out)

	return out
}

func rsByRevision(t *testing.T, base string) map[string]appsv1.ReplicaSet {
	t.Helper()

	out := map[string]appsv1.ReplicaSet{}
	for _, rs := range listDeploymentReplicaSets(t, base).Items {
		out[rs.Annotations["deployment.kubernetes.io/revision"]] = rs
	}

	return out
}

func podNames(t *testing.T, base string) map[string]bool {
	t.Helper()

	out := map[string]bool{}
	for _, p := range listDeploymentPods(t, base).Items {
		out[p.Name] = true
	}

	return out
}

// TestDeployment_RolloutRestartReplacesPods: `kubectl rollout restart` only
// adds a template annotation; that must roll the Pods to a new ReplicaSet.
func TestDeployment_RolloutRestartReplacesPods(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	dep := makeDeployment("web", 2)
	createDeployment(t, base, dep)

	before := podNames(t, base)

	dep.Spec.Template.Annotations = map[string]string{"kubectl.kubernetes.io/restartedAt": "2026-12-22T00:00:00Z"}
	got := putDeployment(t, base, dep)

	after := podNames(t, base)
	if len(after) != 2 {
		t.Fatalf("pods after restart: got %d, want 2", len(after))
	}

	for name := range after {
		if before[name] {
			t.Fatalf("pod %s survived rollout restart; every Pod should be replaced", name)
		}
	}

	if rev := got.Annotations["deployment.kubernetes.io/revision"]; rev != "2" {
		t.Fatalf("deployment revision after restart = %q, want 2", rev)
	}
}

// TestDeployment_RollbackReusesOldReplicaSet: going back to an earlier template
// (what `kubectl rollout undo` does) scales the old ReplicaSet back up under a
// new revision and records the old number in revision-history.
func TestDeployment_RollbackReusesOldReplicaSet(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	dep := makeDeployment("web", 2)
	dep.Annotations = map[string]string{"kubernetes.io/change-cause": "initial"}
	createDeployment(t, base, dep)

	firstUID := rsByRevision(t, base)["1"].UID

	dep.Spec.Template.Spec.Containers[0].Image = "nginx:1.28"
	dep.Annotations = map[string]string{"kubernetes.io/change-cause": "bump image"}
	putDeployment(t, base, dep)

	dep.Spec.Template.Spec.Containers[0].Image = "nginx:1.27"
	dep.Annotations = map[string]string{"kubernetes.io/change-cause": "initial"}
	got := putDeployment(t, base, dep)

	revs := rsByRevision(t, base)
	if len(revs) != 2 {
		t.Fatalf("ReplicaSets after rollback: got %v, want revisions 2 and 3", revs)
	}

	back, ok := revs["3"]
	if !ok || back.UID != firstUID {
		t.Fatalf("revision 3 should be the original ReplicaSet %s brought back, got %v", firstUID, revs)
	}

	if back.Spec.Replicas == nil || *back.Spec.Replicas != 2 {
		t.Fatalf("rolled-back RS replicas = %v, want 2", back.Spec.Replicas)
	}

	if h := back.Annotations["deployment.kubernetes.io/revision-history"]; h != "1" {
		t.Fatalf("revision-history = %q, want 1", h)
	}

	if c := back.Annotations["kubernetes.io/change-cause"]; c != "initial" {
		t.Fatalf("change-cause on rolled-back RS = %q, want initial", c)
	}

	if mid := revs["2"]; mid.Spec.Replicas == nil || *mid.Spec.Replicas != 0 {
		t.Fatalf("revision 2 RS replicas = %v, want 0", mid.Spec.Replicas)
	}

	if rev := got.Annotations["deployment.kubernetes.io/revision"]; rev != "3" {
		t.Fatalf("deployment revision = %q, want 3", rev)
	}

	for _, p := range listDeploymentPods(t, base).Items {
		if !ownedByUID(p.OwnerReferences, firstUID) {
			t.Fatalf("pod %s not owned by the rolled-back RS", p.Name)
		}
	}
}

// TestDeployment_RevisionHistoryLimit keeps only the newest old ReplicaSets.
func TestDeployment_RevisionHistoryLimit(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	limit := int32(1)
	dep := makeDeployment("web", 1)
	dep.Spec.RevisionHistoryLimit = &limit
	createDeployment(t, base, dep)

	for _, img := range []string{"nginx:1.28", "nginx:1.29", "nginx:1.30"} {
		dep.Spec.Template.Spec.Containers[0].Image = img
		putDeployment(t, base, dep)
	}

	revs := rsByRevision(t, base)
	if len(revs) != 2 {
		t.Fatalf("ReplicaSets kept: got %d (%v), want 2 (current + 1 old)", len(revs), revs)
	}

	if _, ok := revs["4"]; !ok {
		t.Fatalf("current revision 4 missing: %v", revs)
	}

	if _, ok := revs["3"]; !ok {
		t.Fatalf("newest old revision 3 should be kept: %v", revs)
	}
}

// TestDeployment_DefaultsAndConditionTimes: apiserver defaults are visible and
// conditions carry timestamps and messages.
func TestDeployment_DefaultsAndConditionTimes(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	got := createDeployment(t, base, makeDeployment("web", 1))

	if got.Spec.RevisionHistoryLimit == nil || *got.Spec.RevisionHistoryLimit != 10 {
		t.Fatalf("revisionHistoryLimit = %v, want 10", got.Spec.RevisionHistoryLimit)
	}

	if got.Spec.ProgressDeadlineSeconds == nil || *got.Spec.ProgressDeadlineSeconds != 600 {
		t.Fatalf("progressDeadlineSeconds = %v, want 600", got.Spec.ProgressDeadlineSeconds)
	}

	if len(got.Status.Conditions) == 0 {
		t.Fatal("no deployment conditions")
	}

	for _, c := range got.Status.Conditions {
		if c.LastUpdateTime.IsZero() || c.LastTransitionTime.IsZero() || c.Message == "" {
			t.Fatalf("condition %s missing timestamps or message: %+v", c.Type, c)
		}
	}
}

// TestDeployment_RolloutEmitsScalingEvents: a template rollout records the
// scale-up of the new ReplicaSet and the scale-down of the old one.
func TestDeployment_RolloutEmitsScalingEvents(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	dep := makeDeployment("web", 2)
	createDeployment(t, base, dep)

	oldName := rsByRevision(t, base)["1"].Name

	dep.Spec.Template.Spec.Containers[0].Image = "nginx:1.28"
	putDeployment(t, base, dep)

	newName := rsByRevision(t, base)["2"].Name

	resp := do(t, http.MethodGet, base+"/api/v1/namespaces/default/events", nil)
	defer resp.Body.Close()

	var events corev1.EventList
	mustDecode(t, resp.Body, &events)

	want := map[string]bool{
		"Scaled up replica set " + newName + " to 2":          false,
		"Scaled down replica set " + oldName + " to 0 from 2": false,
	}

	for _, e := range events.Items {
		if _, ok := want[e.Message]; ok && e.Reason == "ScalingReplicaSet" {
			want[e.Message] = true
		}
	}

	for msg, seen := range want {
		if !seen {
			t.Fatalf("missing ScalingReplicaSet event %q", msg)
		}
	}

	// Rolling back reactivates the old ReplicaSet and records its scale-up.
	dep.Spec.Template.Spec.Containers[0].Image = "nginx:1.27"
	putDeployment(t, base, dep)

	resp2 := do(t, http.MethodGet, base+"/api/v1/namespaces/default/events", nil)
	defer resp2.Body.Close()

	var after corev1.EventList
	mustDecode(t, resp2.Body, &after)

	rollbackUp := "Scaled up replica set " + oldName + " to 2"
	for _, e := range after.Items {
		if e.Message == rollbackUp {
			return
		}
	}

	t.Fatalf("missing rollback event %q", rollbackUp)
}

// TestDeployment_ScaleFromZeroSingleEvent: scaling the current ReplicaSet back
// from zero records one scale-up, not a duplicate.
func TestDeployment_ScaleFromZeroSingleEvent(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	dep := makeDeployment("web", 0)
	createDeployment(t, base, dep)

	dep.Spec.Replicas = ptrInt32(2)
	putDeployment(t, base, dep)

	resp := do(t, http.MethodGet, base+"/api/v1/namespaces/default/events", nil)
	defer resp.Body.Close()

	var events corev1.EventList
	mustDecode(t, resp.Body, &events)

	name := rsByRevision(t, base)["1"].Name
	for _, e := range events.Items {
		if e.Message == "Scaled up replica set "+name+" to 2" && e.Count > 1 {
			t.Fatalf("scale-from-zero event recorded %d times, want 1", e.Count)
		}
	}
}
