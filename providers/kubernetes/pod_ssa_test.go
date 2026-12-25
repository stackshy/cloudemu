package kubernetes_test

import (
	"bytes"
	"io"
	"net/http"
	"testing"
)

func ssaPod(labelValue string) map[string]any {
	return map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{
			"name":   "setup",
			"labels": map[string]any{"job": labelValue},
		},
		"spec": map[string]any{
			"restartPolicy": "Never",
			"containers":    []any{map[string]any{"name": "c", "image": "busybox:1.36"}},
		},
	}
}

func podPhase(obj map[string]any) string {
	status, _ := obj["status"].(map[string]any)
	phase, _ := status["phase"].(string)

	return phase
}

func podLabel(obj map[string]any, key string) string {
	meta, _ := obj["metadata"].(map[string]any)
	labels, _ := meta["labels"].(map[string]any)
	v, _ := labels[key].(string)

	return v
}

// TestPodServerSideApplyCreate: `kubectl apply --server-side` (and Helm 4) of a
// Pod that does not exist must create it, like a real apiserver does.
func TestPodServerSideApplyCreate(t *testing.T) {
	base, done := newFixture(t)
	defer done()

	podURL := base + "/api/v1/namespaces/default/pods/setup"

	resp := apply(t, podURL, "helm", false, ssaPod("init"))
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("apply-create Pod: got %d, want 201 (%s)", resp.StatusCode, body)
	}

	resp.Body.Close()

	g := do(t, http.MethodGet, podURL, nil)
	if g.StatusCode != http.StatusOK {
		g.Body.Close()
		t.Fatalf("GET after apply-create Pod: got %d, want 200", g.StatusCode)
	}

	created := decodeMap(t, g.Body)
	g.Body.Close()

	if mf := managedFieldsOfObj(t, created); !hasApplyEntry(mf, "helm") {
		t.Fatalf("apply-created Pod has no Apply managedFields entry for helm: %v", mf)
	}

	if phase := podPhase(created); phase != "Running" {
		t.Fatalf("apply-created Pod phase = %q, want Running (same as POST create)", phase)
	}

	uid, creation := identityOf(t, created)
	if uid == "" || creation == "" {
		t.Fatalf("apply-created Pod missing uid/creationTimestamp: uid=%q creation=%q", uid, creation)
	}

	// A second apply by the same manager updates the Pod in place: 200, the new
	// label lands, and identity, status and the Apply entry are kept.
	upd := apply(t, podURL, "helm", false, ssaPod("upgrade"))
	if upd.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(upd.Body)
		upd.Body.Close()
		t.Fatalf("re-apply Pod: got %d, want 200 (%s)", upd.StatusCode, body)
	}

	updated := decodeMap(t, upd.Body)
	upd.Body.Close()

	if got := podLabel(updated, "job"); got != "upgrade" {
		t.Fatalf("re-apply Pod label job = %q, want upgrade", got)
	}

	if u2, c2 := identityOf(t, updated); u2 != uid || c2 != creation {
		t.Fatalf("re-apply changed identity: uid %q->%q creation %q->%q", uid, u2, creation, c2)
	}

	if phase := podPhase(updated); phase != "Running" {
		t.Fatalf("re-apply Pod phase = %q, want Running", phase)
	}

	if mf := managedFieldsOfObj(t, updated); !hasApplyEntry(mf, "helm") {
		t.Fatalf("re-apply dropped the Apply managedFields entry for helm: %v", mf)
	}

	// Another manager changing a field helm owns, without force, conflicts.
	other := apply(t, podURL, "kubectl", false, ssaPod("other"))
	otherStatus := other.StatusCode
	other.Body.Close()

	if otherStatus != http.StatusConflict {
		t.Fatalf("conflicting apply by a second manager: got %d, want 409", otherStatus)
	}
}

// TestPodServerSideApplyCreateDryRun: a dry-run apply-create echoes the Pod but
// must not store it.
func TestPodServerSideApplyCreateDryRun(t *testing.T) {
	base, done := newFixture(t)
	defer done()

	podURL := base + "/api/v1/namespaces/default/pods/setup"

	req, err := http.NewRequest(http.MethodPatch, podURL+"?fieldManager=helm&dryRun=All",
		bytes.NewReader(mustJSON(t, ssaPod("init"))))
	if err != nil {
		t.Fatalf("new dry-run apply request: %v", err)
	}

	req.Header.Set("Content-Type", "application/apply-patch+yaml")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("dry-run apply: %v", err)
	}

	status := resp.StatusCode
	resp.Body.Close()

	if status != http.StatusCreated {
		t.Fatalf("dry-run apply-create Pod: got %d, want 201", status)
	}

	g := do(t, http.MethodGet, podURL, nil)
	g.Body.Close()

	if g.StatusCode != http.StatusNotFound {
		t.Fatalf("GET after dry-run apply-create: got %d, want 404 (not persisted)", g.StatusCode)
	}
}

// TestPodPatchNodeNameImmutable: once a Pod is bound, an apply or a merge patch
// that moves it to another node is rejected with 422, as on a real apiserver.
func TestPodPatchNodeNameImmutable(t *testing.T) {
	base, done := newFixture(t)
	defer done()

	podURL := base + "/api/v1/namespaces/default/pods/setup"

	created := apply(t, podURL, "helm", false, ssaPod("init"))
	created.Body.Close()

	moved := ssaPod("init")
	moved["spec"].(map[string]any)["nodeName"] = "other-node"

	resp := apply(t, podURL, "helm", true, moved)
	status := resp.StatusCode
	resp.Body.Close()

	if status != http.StatusUnprocessableEntity {
		t.Fatalf("apply changing spec.nodeName: got %d, want 422", status)
	}

	req, err := http.NewRequest(http.MethodPatch, podURL,
		bytes.NewReader([]byte(`{"spec":{"nodeName":"other-node"}}`)))
	if err != nil {
		t.Fatalf("new merge patch request: %v", err)
	}

	req.Header.Set("Content-Type", "application/merge-patch+json")

	mp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("merge patch: %v", err)
	}

	mpStatus := mp.StatusCode
	mp.Body.Close()

	if mpStatus != http.StatusUnprocessableEntity {
		t.Fatalf("merge patch changing spec.nodeName: got %d, want 422", mpStatus)
	}
}
