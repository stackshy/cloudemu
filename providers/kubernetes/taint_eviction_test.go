// Tests for NoExecute taint eviction, tolerationSeconds, DefaultTolerationSeconds
// admission and the DaemonSet tolerations (#893).

package kubernetes_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
)

const evictNode = "cloudemu-node-1"

type evictFixture struct {
	base  string
	clock *config.FakeClock
	api   *kubernetes.APIServer
	state *kubernetes.ClusterState
}

func newEvictFixture(t *testing.T, progression bool) *evictFixture {
	t.Helper()

	api := kubernetes.NewAPIServer()
	clock := config.NewFakeClock(time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC))
	api.SetClock(clock)
	api.SetNodeCount(3)
	api.SetLifecycleProgression(progression)

	uid, state := api.RegisterCluster()
	ts := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(ts.Close)
	api.SetBaseURL(ts.URL)

	return &evictFixture{base: ts.URL + "/k8s/" + uid, clock: clock, api: api, state: state}
}

func patchJSON(t *testing.T, url string, body any) {
	t.Helper()

	req, err := http.NewRequest(http.MethodPatch, url, bytes.NewReader(mustJSON(t, body)))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/merge-patch+json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch %s: status %d", url, resp.StatusCode)
	}
}

func (f *evictFixture) taint(t *testing.T, taints ...map[string]any) {
	t.Helper()

	list := make([]any, 0, len(taints))
	for _, tt := range taints {
		list = append(list, tt)
	}

	patchJSON(t, f.base+"/api/v1/nodes/"+evictNode, map[string]any{"spec": map[string]any{"taints": list}})
}

func (f *evictFixture) createPod(t *testing.T, name string, tols []any, extraMeta map[string]any) {
	t.Helper()

	meta := map[string]any{"name": name}
	for k, v := range extraMeta {
		meta[k] = v
	}

	spec := map[string]any{
		"nodeSelector": map[string]any{"kubernetes.io/hostname": evictNode},
		"containers":   []any{map[string]any{"name": "c", "image": "nginx"}},
	}
	if tols != nil {
		spec["tolerations"] = tols
	}

	resp := do(t, http.MethodPost, f.base+"/api/v1/namespaces/default/pods",
		mustJSON(t, map[string]any{"apiVersion": "v1", "kind": "Pod", "metadata": meta, "spec": spec}))
	resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create pod %s: %d", name, resp.StatusCode)
	}
}

func (f *evictFixture) podStatus(t *testing.T, name string) int {
	t.Helper()

	resp := do(t, http.MethodGet, f.base+"/api/v1/namespaces/default/pods/"+name, nil)
	resp.Body.Close()

	return resp.StatusCode
}

func (f *evictFixture) advance(d time.Duration) {
	f.clock.Advance(d)
	f.api.TickAll(context.Background())
}

func noExec(key, value string) map[string]any {
	return map[string]any{"key": key, "value": value, "effect": "NoExecute"}
}

func tol(key, effect string, seconds *int64) map[string]any {
	m := map[string]any{"key": key, "operator": "Exists", "effect": effect}
	if seconds != nil {
		m["tolerationSeconds"] = *seconds
	}

	return m
}

func i64(v int64) *int64 { return &v }

func TestTaintEviction_UntoleratedPodEvictedImmediately(t *testing.T) {
	f := newEvictFixture(t, false)
	f.createPod(t, "victim", nil, nil)
	f.createPod(t, "survivor", []any{tol("dedicated", "NoExecute", nil)}, nil)

	f.taint(t, noExec("dedicated", "x"))

	if got := f.podStatus(t, "victim"); got != http.StatusNotFound {
		t.Fatalf("untolerated pod status = %d, want 404 (evicted)", got)
	}

	if got := f.podStatus(t, "survivor"); got != http.StatusOK {
		t.Fatalf("tolerating pod status = %d, want 200", got)
	}

	resp := do(t, http.MethodGet, f.base+"/api/v1/namespaces/default/events", nil)
	defer resp.Body.Close()

	buf := new(bytes.Buffer)
	_, _ = buf.ReadFrom(resp.Body)

	if !strings.Contains(buf.String(), "TaintManagerEviction") ||
		!strings.Contains(buf.String(), "Marking for deletion Pod default/victim") {
		t.Fatalf("missing TaintManagerEviction event: %s", buf.String())
	}
}

func TestTaintEviction_TolerationSecondsExpires(t *testing.T) {
	f := newEvictFixture(t, false)
	f.createPod(t, "timed", []any{tol("dedicated", "NoExecute", i64(60))}, nil)

	f.taint(t, noExec("dedicated", "x"))
	f.advance(59 * time.Second)

	if got := f.podStatus(t, "timed"); got != http.StatusOK {
		t.Fatalf("pod gone at +59s (status %d), want still present", got)
	}

	f.advance(2 * time.Second)

	if got := f.podStatus(t, "timed"); got != http.StatusNotFound {
		t.Fatalf("pod status at +61s = %d, want 404", got)
	}
}

func TestTaintEviction_ForeverToleratedStays(t *testing.T) {
	f := newEvictFixture(t, false)
	f.createPod(t, "forever", []any{tol("dedicated", "", nil)}, nil)

	f.taint(t, noExec("dedicated", "x"))
	f.advance(24 * time.Hour)

	if got := f.podStatus(t, "forever"); got != http.StatusOK {
		t.Fatalf("pod tolerating without seconds status = %d, want 200", got)
	}
}

func TestTaintEviction_TaintRemovalCancelsEviction(t *testing.T) {
	f := newEvictFixture(t, false)
	f.createPod(t, "timed", []any{tol("dedicated", "NoExecute", i64(60))}, nil)

	f.taint(t, noExec("dedicated", "x"))
	f.advance(30 * time.Second)
	f.taint(t)
	f.advance(10 * time.Minute)

	if got := f.podStatus(t, "timed"); got != http.StatusOK {
		t.Fatalf("pod status = %d after taint removal, want 200", got)
	}

	// Re-adding the taint starts a fresh window.
	f.taint(t, noExec("dedicated", "x"))
	f.advance(59 * time.Second)

	if got := f.podStatus(t, "timed"); got != http.StatusOK {
		t.Fatalf("pod evicted before the fresh window elapsed (status %d)", got)
	}
}

func TestTaintEviction_MinimumAcrossTolerationsAndUntoleratedTaint(t *testing.T) {
	f := newEvictFixture(t, false)
	f.createPod(t, "min", []any{tol("a", "NoExecute", i64(300)), tol("b", "NoExecute", i64(30))}, nil)
	f.createPod(t, "partial", []any{tol("a", "NoExecute", i64(300))}, nil)

	f.taint(t, noExec("a", ""), noExec("b", ""))

	if got := f.podStatus(t, "partial"); got != http.StatusNotFound {
		t.Fatalf("pod with an untolerated NoExecute taint status = %d, want immediate eviction", got)
	}

	f.advance(31 * time.Second)

	if got := f.podStatus(t, "min"); got != http.StatusNotFound {
		t.Fatalf("pod status = %d, want evicted at the smallest tolerationSeconds", got)
	}
}

func TestTaintEviction_NonNoExecuteTaintsAndEffectMismatch(t *testing.T) {
	f := newEvictFixture(t, false)
	f.createPod(t, "plain", nil, nil)
	f.createPod(t, "wrong-effect", []any{tol("k", "NoSchedule", nil)}, nil)

	f.taint(t, map[string]any{"key": "k", "effect": "NoSchedule"}, map[string]any{"key": "p", "effect": "PreferNoSchedule"})

	if got := f.podStatus(t, "plain"); got != http.StatusOK {
		t.Fatalf("NoSchedule taint evicted a pod (status %d)", got)
	}

	f.taint(t, noExec("k", ""))

	if got := f.podStatus(t, "wrong-effect"); got != http.StatusNotFound {
		t.Fatalf("NoSchedule toleration saved a pod from a NoExecute taint (status %d)", got)
	}
}

func TestTaintEviction_TimeAddedStamped(t *testing.T) {
	f := newEvictFixture(t, false)
	f.taint(t, noExec("k", "v"))

	resp := do(t, http.MethodGet, f.base+"/api/v1/nodes/"+evictNode, nil)
	defer resp.Body.Close()

	node := decodeMap(t, resp.Body)
	spec, _ := node["spec"].(map[string]any)
	taints, _ := spec["taints"].([]any)
	first, _ := taints[0].(map[string]any)

	if first["timeAdded"] != "2026-03-01T12:00:00Z" {
		t.Fatalf("timeAdded = %v, want 2026-03-01T12:00:00Z", first["timeAdded"])
	}
}

func TestTaintEviction_ProgressionTerminatesThenReaps(t *testing.T) {
	f := newEvictFixture(t, true)
	f.createPod(t, "victim", nil, nil)
	f.advance(5 * time.Second)
	f.advance(5 * time.Second)
	f.createPod(t, "held", nil, map[string]any{"finalizers": []any{"example.com/hold"}})

	f.taint(t, noExec("k", ""))

	resp := do(t, http.MethodGet, f.base+"/api/v1/namespaces/default/pods/victim", nil)
	body := decodeMap(t, resp.Body)
	resp.Body.Close()

	meta, _ := body["metadata"].(map[string]any)
	if meta["deletionTimestamp"] == nil {
		t.Fatalf("evicted pod under progression must be Terminating: %v", meta)
	}

	status, _ := body["status"].(map[string]any)
	conds, _ := status["conditions"].([]any)
	found := false

	for _, c := range conds {
		cm, _ := c.(map[string]any)
		if cm["type"] == "DisruptionTarget" && cm["reason"] == "DeletionByTaintManager" {
			found = true
		}
	}

	if !found {
		t.Fatalf("missing DisruptionTarget condition: %v", conds)
	}

	f.advance(2 * time.Second)

	if got := f.podStatus(t, "victim"); got != http.StatusNotFound {
		t.Fatalf("victim status = %d after reap tick, want 404", got)
	}

	// The finalizer pod is held in Terminating, not removed.
	f.advance(time.Hour)

	if got := f.podStatus(t, "held"); got != http.StatusOK {
		t.Fatalf("pod with a finalizer status = %d, want still present", got)
	}
}

func TestDefaultTolerationSeconds(t *testing.T) {
	f := newEvictFixture(t, false)
	f.createPod(t, "plain", nil, nil)
	f.createPod(t, "own", []any{tol("node.kubernetes.io/not-ready", "NoExecute", i64(10))}, nil)

	tolsOf := func(name string) []any {
		resp := do(t, http.MethodGet, f.base+"/api/v1/namespaces/default/pods/"+name, nil)
		defer resp.Body.Close()

		spec, _ := decodeMap(t, resp.Body)["spec"].(map[string]any)
		out, _ := spec["tolerations"].([]any)

		return out
	}

	plain := tolsOf("plain")
	if len(plain) != 2 {
		t.Fatalf("default tolerations = %v, want not-ready + unreachable", plain)
	}

	for _, raw := range plain {
		m, _ := raw.(map[string]any)
		if m["effect"] != "NoExecute" || m["operator"] != "Exists" || m["tolerationSeconds"] != float64(300) {
			t.Fatalf("bad default toleration %v", m)
		}
	}

	own := tolsOf("own")
	if len(own) != 2 {
		t.Fatalf("tolerations with user not-ready = %v, want user's + unreachable only", own)
	}

	first, _ := own[0].(map[string]any)
	if first["tolerationSeconds"] != float64(10) {
		t.Fatalf("user toleration overwritten: %v", first)
	}
}

func TestTaintEviction_DaemonSetPodToleratesNotReady(t *testing.T) {
	f := newEvictFixture(t, false)

	ds := map[string]any{
		"apiVersion": "apps/v1", "kind": "DaemonSet",
		"metadata": map[string]any{"name": "agent"},
		"spec": map[string]any{
			"selector": map[string]any{"matchLabels": map[string]any{"app": "agent"}},
			"template": map[string]any{
				"metadata": map[string]any{"labels": map[string]any{"app": "agent"}},
				"spec":     map[string]any{"containers": []any{map[string]any{"name": "c", "image": "nginx"}}},
			},
		},
	}

	resp := do(t, http.MethodPost, f.base+"/apis/apps/v1/namespaces/default/daemonsets", mustJSON(t, ds))
	resp.Body.Close()

	nodePods := func() int {
		n := 0
		for _, v := range podPlacements(t, f.base, "default") {
			if v.node == evictNode {
				n++
			}
		}

		return n
	}

	if nodePods() != 1 {
		t.Fatalf("daemonset pod not placed on %s", evictNode)
	}

	f.taint(t, noExec("node.kubernetes.io/not-ready", ""))
	f.advance(time.Hour)

	if nodePods() != 1 {
		t.Fatal("daemonset pod evicted by a not-ready NoExecute taint, want it to stay")
	}

	f.taint(t, noExec("custom", ""))

	if nodePods() != 0 {
		t.Fatal("daemonset pod survived an untolerated custom NoExecute taint")
	}
}

func TestTaintEviction_ConcurrentWritesAndTicks(t *testing.T) {
	f := newEvictFixture(t, false)

	var wg sync.WaitGroup

	wg.Add(3)

	go func() {
		defer wg.Done()

		for i := 0; i < 20; i++ {
			f.taint(t, noExec("k", ""))
			f.taint(t)
		}
	}()

	go func() {
		defer wg.Done()

		for i := 0; i < 20; i++ {
			resp := do(t, http.MethodPost, f.base+"/api/v1/namespaces/default/pods", mustJSON(t, map[string]any{
				"apiVersion": "v1", "kind": "Pod",
				"metadata": map[string]any{"name": "p" + strings.Repeat("x", i)},
				"spec": map[string]any{
					"nodeSelector": map[string]any{"kubernetes.io/hostname": evictNode},
					"containers":   []any{map[string]any{"name": "c", "image": "nginx"}},
				},
			}))
			resp.Body.Close()
		}
	}()

	go func() {
		defer wg.Done()

		for i := 0; i < 50; i++ {
			f.api.TickAll(context.Background())
			f.state.TickTaintEviction()
		}
	}()

	wg.Wait()
}

func TestTaintEviction_ProgressionMarksTerminatingAtDeadline(t *testing.T) {
	f := newEvictFixture(t, true)
	f.createPod(t, "timed", []any{tol("dedicated", "NoExecute", i64(5))}, nil)

	deleting := func() bool {
		resp := do(t, http.MethodGet, f.base+"/api/v1/namespaces/default/pods/timed", nil)
		defer resp.Body.Close()

		if resp.StatusCode == http.StatusNotFound {
			return true
		}

		meta, _ := decodeMap(t, resp.Body)["metadata"].(map[string]any)

		return meta["deletionTimestamp"] != nil
	}

	f.taint(t, noExec("dedicated", "x"))

	for i := 0; i < 4; i++ {
		f.advance(time.Second)

		if deleting() {
			t.Fatalf("pod marked for deletion at +%ds, before the 5s deadline", i+1)
		}
	}

	f.advance(time.Second)

	if !deleting() {
		t.Fatal("pod not marked for deletion at the 5s deadline under progression")
	}
}
