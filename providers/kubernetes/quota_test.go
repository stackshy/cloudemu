package kubernetes_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	k8sdriver "github.com/stackshy/cloudemu/v2/services/kubernetescluster/driver"
)

// TestResourceQuota_ObjectCountEnforced pins the object-count enforcement a
// real apiserver's quota admission plugin performs: a ResourceQuota capping
// "pods" at 1 lets the first Pod through and rejects the second with 403.
func TestResourceQuota_ObjectCountEnforced(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	quota := &corev1.ResourceQuota{
		TypeMeta:   metav1.TypeMeta{Kind: "ResourceQuota", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{Name: "pod-quota"},
		Spec:       corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{"pods": resource.MustParse("1")}},
	}

	resp := do(t, http.MethodPost, base+"/api/v1/namespaces/default/resourcequotas", mustJSON(t, quota))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create quota: got %d, want 201", resp.StatusCode)
	}

	resp.Body.Close()

	first := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "web-1"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "nginx:1.27"}}},
	}

	resp = do(t, http.MethodPost, base+"/api/v1/namespaces/default/pods", mustJSON(t, first))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create first pod: got %d, want 201", resp.StatusCode)
	}

	resp.Body.Close()

	second := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "web-2"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "nginx:1.27"}}},
	}

	resp = do(t, http.MethodPost, base+"/api/v1/namespaces/default/pods", mustJSON(t, second))
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("create second pod: got %d, want 403", resp.StatusCode)
	}

	var status metav1.Status
	mustDecode(t, resp.Body, &status)

	if status.Reason != metav1.StatusReasonForbidden {
		t.Fatalf("status reason: got %q, want Forbidden", status.Reason)
	}

	// The rejected create must not have been counted; the namespace still has
	// exactly the one Pod the quota allowed.
	resp = do(t, http.MethodGet, base+"/api/v1/namespaces/default/pods", nil)

	var list corev1.PodList
	mustDecode(t, resp.Body, &list)

	if len(list.Items) != 1 {
		t.Fatalf("pods after denied create: got %d, want 1", len(list.Items))
	}
}

// TestResourceQuota_NoQuotaNoEnforcement pins that a namespace with no
// ResourceQuota object never gets denials; existing tests and callers that
// create many Pods in a namespace without a quota must keep working.
func TestResourceQuota_NoQuotaNoEnforcement(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	for i := range 3 {
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "web-" + string(rune('a'+i))},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "nginx:1.27"}}},
		}

		resp := do(t, http.MethodPost, base+"/api/v1/namespaces/default/pods", mustJSON(t, pod))
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create pod %d: got %d, want 201", i, resp.StatusCode)
		}

		resp.Body.Close()
	}
}

const quotasPath = "/api/v1/namespaces/default/resourcequotas"

// createObject POSTs obj and fails the test unless it is created.
func createObject(t *testing.T, url string, obj any) {
	t.Helper()

	resp := do(t, http.MethodPost, url, mustJSON(t, obj))
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST %s: got %d, want 201", url, resp.StatusCode)
	}
}

func newQuota(hard corev1.ResourceList) *corev1.ResourceQuota {
	return &corev1.ResourceQuota{
		TypeMeta:   metav1.TypeMeta{Kind: "ResourceQuota", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{Name: "q"},
		Spec:       corev1.ResourceQuotaSpec{Hard: hard},
	}
}

func newConfigMap(name string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		TypeMeta:   metav1.TypeMeta{Kind: "ConfigMap", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{Name: name},
	}
}

func newQuotaPod(name string, phase corev1.PodPhase) *corev1.Pod {
	return &corev1.Pod{
		TypeMeta:   metav1.TypeMeta{Kind: "Pod", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "nginx:1.27"}}},
		Status:     corev1.PodStatus{Phase: phase},
	}
}

// wantQuotaStatus GETs the quota "q" and checks its whole status.
func wantQuotaStatus(t *testing.T, base string, hard, used map[corev1.ResourceName]string) {
	t.Helper()

	resp := do(t, http.MethodGet, base+quotasPath+"/q", nil)

	var got corev1.ResourceQuota
	mustDecode(t, resp.Body, &got)
	resp.Body.Close()

	check := func(field string, list corev1.ResourceList, want map[corev1.ResourceName]string) {
		if len(list) != len(want) {
			t.Errorf("status.%s: got %v, want %v", field, list, want)
		}

		for name, value := range want {
			if q, ok := list[name]; !ok || q.String() != value {
				t.Errorf("status.%s[%s]: got %q (set: %t), want %q", field, name, q.String(), ok, value)
			}
		}
	}

	check("hard", got.Status.Hard, hard)
	check("used", got.Status.Used, used)
}

// TestResourceQuota_StatusFilledOnCreate pins that a new quota reports the
// objects that were in the namespace before it.
func TestResourceQuota_StatusFilledOnCreate(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	createObject(t, base+"/api/v1/namespaces/default/configmaps", newConfigMap("existing"))
	createObject(t, base+"/api/v1/namespaces/default/pods", newQuotaPod("running", ""))
	createObject(t, base+"/api/v1/namespaces/default/pods", newQuotaPod("failed", corev1.PodFailed))
	createObject(t, base+quotasPath, newQuota(corev1.ResourceList{
		"configmaps":              resource.MustParse("10"),
		"pods":                    resource.MustParse("5"),
		"count/pods":              resource.MustParse("6"),
		"count/deployments.apps":  resource.MustParse("2"),
		"requests.cpu":            resource.MustParse("4"),
		"requests.nvidia.com/gpu": resource.MustParse("2"),
	}))

	wantQuotaStatus(t, base,
		map[corev1.ResourceName]string{
			"configmaps": "10", "pods": "5", "count/pods": "6", "count/deployments.apps": "2",
			"requests.cpu": "4", "requests.nvidia.com/gpu": "2",
		},
		map[corev1.ResourceName]string{
			"configmaps": "1", "pods": "1", "count/pods": "2", "count/deployments.apps": "0", "requests.cpu": "0",
		})
}

// TestResourceQuota_StatusFilledOnChange pins that a PUT and a PATCH of a
// quota's spec both recompute its status.
func TestResourceQuota_StatusFilledOnChange(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	createObject(t, base+"/api/v1/namespaces/default/configmaps", newConfigMap("existing"))
	createObject(t, base+quotasPath, newQuota(corev1.ResourceList{"pods": resource.MustParse("5")}))

	resp := do(t, http.MethodPut, base+quotasPath+"/q",
		mustJSON(t, newQuota(corev1.ResourceList{"configmaps": resource.MustParse("3")})))
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT quota: got %d, want 200", resp.StatusCode)
	}

	wantQuotaStatus(t, base,
		map[corev1.ResourceName]string{"configmaps": "3"},
		map[corev1.ResourceName]string{"configmaps": "1"})

	resp = do(t, http.MethodPatch, base+quotasPath+"/q",
		[]byte(`{"spec":{"hard":{"configmaps":"4","secrets":"2"}}}`))
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH quota: got %d, want 200", resp.StatusCode)
	}

	wantQuotaStatus(t, base,
		map[corev1.ResourceName]string{"configmaps": "4", "secrets": "2"},
		map[corev1.ResourceName]string{"configmaps": "1", "secrets": "0"})
}

// TestResourceQuota_FinishedJobPodNotCounted pins that the Succeeded Pod of a
// completed Job leaves room for a new Pod under pods=1, and that the running
// Pod then uses up the quota.
func TestResourceQuota_FinishedJobPodNotCounted(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	createObject(t, base+quotasPath, newQuota(corev1.ResourceList{"pods": resource.MustParse("1")}))
	createObject(t, base+"/apis/batch/v1/namespaces/default/jobs", &batchv1.Job{
		TypeMeta:   metav1.TypeMeta{Kind: "Job", APIVersion: "batch/v1"},
		ObjectMeta: metav1.ObjectMeta{Name: "once"},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyNever,
			Containers:    []corev1.Container{{Name: "app", Image: "busybox:1.36"}},
		}}},
	})

	podsURL := base + "/api/v1/namespaces/default/pods"

	resp := do(t, http.MethodGet, podsURL, nil)

	var list corev1.PodList
	mustDecode(t, resp.Body, &list)
	resp.Body.Close()

	if len(list.Items) != 1 || list.Items[0].Status.Phase != corev1.PodSucceeded {
		t.Fatalf("pods after the job: got %+v, want one Succeeded pod", list.Items)
	}

	createObject(t, podsURL, newQuotaPod("web-1", ""))
	wantQuotaStatus(t, base,
		map[corev1.ResourceName]string{"pods": "1"},
		map[corev1.ResourceName]string{"pods": "1"})

	resp = do(t, http.MethodPost, podsURL, mustJSON(t, newQuotaPod("web-2", "")))
	resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("create second running pod: got %d, want 403", resp.StatusCode)
	}
}

const podsPath = "/api/v1/namespaces/default/pods"

// newScopedQuota is the quota "q" with hard limits that only pods in every one
// of scopes count against.
func newScopedQuota(hard corev1.ResourceList, scopes ...corev1.ResourceQuotaScope) *corev1.ResourceQuota {
	quota := newQuota(hard)
	quota.Spec.Scopes = scopes

	return quota
}

func newCPUPod(name string) *corev1.Pod {
	pod := newQuotaPod(name, "")
	pod.Spec.Containers[0].Resources.Requests = corev1.ResourceList{"cpu": resource.MustParse("100m")}

	return pod
}

// wantForbidden POSTs obj and fails the test unless it is refused with the 403
// of the exceeded quota "q". It returns the message of that Status.
func wantForbidden(t *testing.T, url string, obj any) string {
	t.Helper()

	resp := do(t, http.MethodPost, url, mustJSON(t, obj))
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("POST %s: got %d, want 403", url, resp.StatusCode)
	}

	var status metav1.Status
	mustDecode(t, resp.Body, &status)

	if status.Reason != metav1.StatusReasonForbidden {
		t.Errorf("POST %s: got reason %q, want Forbidden", url, status.Reason)
	}

	if !strings.Contains(status.Message, "exceeded quota: q,") {
		t.Errorf("POST %s: got message %q, want it to contain \"exceeded quota: q,\"", url, status.Message)
	}

	return status.Message
}

// TestResourceQuota_SubmittedPhaseNotTrusted pins that a finished phase in the
// body of a create does not get a Pod past pods=0.
func TestResourceQuota_SubmittedPhaseNotTrusted(t *testing.T) {
	for _, phase := range []corev1.PodPhase{corev1.PodSucceeded, corev1.PodFailed} {
		t.Run(string(phase), func(t *testing.T) {
			base, cleanup := newFixture(t)
			t.Cleanup(cleanup)

			createObject(t, base+quotasPath, newQuota(corev1.ResourceList{"pods": resource.MustParse("0")}))
			wantForbidden(t, base+podsPath, newQuotaPod("done", phase))
			wantForbidden(t, base+podsPath+"?dryRun=All", newQuotaPod("done", phase))

			resp := do(t, http.MethodGet, base+podsPath+"/done", nil)
			resp.Body.Close()

			if resp.StatusCode != http.StatusNotFound {
				t.Errorf("GET refused pod: got %d, want 404", resp.StatusCode)
			}

			wantQuotaStatus(t, base,
				map[corev1.ResourceName]string{"pods": "0"},
				map[corev1.ResourceName]string{"pods": "0"})
		})
	}
}

// TestResourceQuota_StoredFinishedPodNotCounted pins that a Pod admitted and
// stored as finished is in the used count of count/pods, but not of pods.
func TestResourceQuota_StoredFinishedPodNotCounted(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	hard := map[corev1.ResourceName]string{"pods": "1", "count/pods": "5"}

	createObject(t, base+quotasPath, newQuota(corev1.ResourceList{
		"pods": resource.MustParse("1"), "count/pods": resource.MustParse("5"),
	}))

	createObject(t, base+podsPath, newQuotaPod("done", corev1.PodSucceeded))
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{"pods": "0", "count/pods": "1"})

	createObject(t, base+podsPath, newQuotaPod("running", ""))
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{"pods": "1", "count/pods": "2"})
}

// wantPodPhase checks the phase of the stored Pod name.
func wantPodPhase(t *testing.T, base, name string, want corev1.PodPhase) {
	t.Helper()

	resp := do(t, http.MethodGet, base+podsPath+"/"+name, nil)
	defer resp.Body.Close()

	var got corev1.Pod
	mustDecode(t, resp.Body, &got)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET pod %s: got %d, want 200", name, resp.StatusCode)
	}

	if got.Status.Phase != want {
		t.Fatalf("stored phase of pod %s: got %q, want %q", name, got.Status.Phase, want)
	}
}

// TestResourceQuota_PatchToFinishedReleases pins that a PATCH that finishes a
// running Pod drops it from the used count at once, and that a new Pod then
// takes its place under pods=1.
func TestResourceQuota_PatchToFinishedReleases(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	hard := map[corev1.ResourceName]string{"pods": "1"}

	createObject(t, base+quotasPath, newQuota(corev1.ResourceList{"pods": resource.MustParse("1")}))
	createObject(t, base+podsPath, newQuotaPod("web-1", ""))
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{"pods": "1"})

	resp := mergePatch(t, base+podsPath+"/web-1", `{"status":{"phase":"Succeeded"}}`)
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH pod: got %d, want 200", resp.StatusCode)
	}

	wantPodPhase(t, base, "web-1", corev1.PodSucceeded)
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{"pods": "0"})

	createObject(t, base+podsPath, newQuotaPod("web-2", ""))
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{"pods": "1"})
}

// TestResourceQuota_PutToFinishedReleases pins that a PUT that finishes a
// running Pod drops it from the used count at once.
func TestResourceQuota_PutToFinishedReleases(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	hard := map[corev1.ResourceName]string{"pods": "1"}

	createObject(t, base+quotasPath, newQuota(corev1.ResourceList{"pods": resource.MustParse("1")}))
	createObject(t, base+podsPath, newQuotaPod("web-1", ""))
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{"pods": "1"})

	resp := do(t, http.MethodGet, base+podsPath+"/web-1", nil)

	var pod corev1.Pod
	mustDecode(t, resp.Body, &pod)

	pod.Status.Phase = corev1.PodSucceeded

	resp = do(t, http.MethodPut, base+podsPath+"/web-1", mustJSON(t, &pod))
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT pod: got %d, want 200", resp.StatusCode)
	}

	wantPodPhase(t, base, "web-1", corev1.PodSucceeded)
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{"pods": "0"})
}

// TestResourceQuota_MessageNamesExceededKey pins that a refusal names the hard
// key as the quota spells it, in the bare and in the count/ form.
func TestResourceQuota_MessageNamesExceededKey(t *testing.T) {
	pod := func(name string) any { return newQuotaPod(name, "") }
	claim := func(name string) any {
		return &corev1.PersistentVolumeClaim{
			TypeMeta:   metav1.TypeMeta{Kind: "PersistentVolumeClaim", APIVersion: "v1"},
			ObjectMeta: metav1.ObjectMeta{Name: name},
		}
	}

	tests := []struct {
		key    corev1.ResourceName
		plural string
		path   string
		obj    func(name string) any
	}{
		{"pods", "pods", podsPath, pod},
		{"count/pods", "pods", podsPath, pod},
		{"persistentvolumeclaims", "persistentvolumeclaims", "/api/v1/namespaces/default/persistentvolumeclaims", claim},
		{"count/persistentvolumeclaims", "persistentvolumeclaims", "/api/v1/namespaces/default/persistentvolumeclaims", claim},
	}

	for _, tc := range tests {
		t.Run(string(tc.key), func(t *testing.T) {
			base, cleanup := newFixture(t)
			t.Cleanup(cleanup)

			createObject(t, base+quotasPath, newQuota(corev1.ResourceList{tc.key: resource.MustParse("1")}))
			createObject(t, base+tc.path, tc.obj("first"))

			want := fmt.Sprintf("%s %q is forbidden: exceeded quota: q, requested: %[3]s=1, used: %[3]s=1, limited: %[3]s=1",
				tc.plural, "second", tc.key)
			if got := wantForbidden(t, base+tc.path, tc.obj("second")); got != want {
				t.Errorf("message: got %q, want %q", got, want)
			}
		})
	}
}

// TestResourceQuota_NotBestEffortStatus pins that a BestEffort pod is not in
// the used count of a NotBestEffort quota, and that a pod with a request is,
// both when the quota is created and when a pod is created after it.
func TestResourceQuota_NotBestEffortStatus(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	hard := map[corev1.ResourceName]string{"pods": "5", "count/pods": "5"}

	createObject(t, base+podsPath, newQuotaPod("best-effort", ""))
	createObject(t, base+quotasPath, newScopedQuota(corev1.ResourceList{
		"pods": resource.MustParse("5"), "count/pods": resource.MustParse("5"),
	}, corev1.ResourceQuotaScopeNotBestEffort))
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{"pods": "0", "count/pods": "0"})

	createObject(t, base+podsPath, newQuotaPod("best-effort-2", ""))
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{"pods": "0", "count/pods": "0"})

	createObject(t, base+podsPath, newCPUPod("burstable"))
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{"pods": "1", "count/pods": "1"})
}

// TestResourceQuota_NotBestEffortEnforced pins that a NotBestEffort quota with
// pods=0 accepts a BestEffort pod and refuses a pod with a CPU request.
func TestResourceQuota_NotBestEffortEnforced(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	createObject(t, base+quotasPath, newScopedQuota(
		corev1.ResourceList{"pods": resource.MustParse("0")}, corev1.ResourceQuotaScopeNotBestEffort))

	createObject(t, base+podsPath, newQuotaPod("best-effort", ""))
	wantForbidden(t, base+podsPath, newCPUPod("burstable"))
	wantForbidden(t, base+podsPath+"?dryRun=All", newCPUPod("burstable"))

	wantQuotaStatus(t, base,
		map[corev1.ResourceName]string{"pods": "0"},
		map[corev1.ResourceName]string{"pods": "0"})
}

// TestResourceQuota_ScopesSelectPods pins which pods each scope counts.
func TestResourceQuota_ScopesSelectPods(t *testing.T) {
	selector := func(op corev1.ScopeSelectorOperator, values ...string) corev1.ResourceQuotaSpec {
		return corev1.ResourceQuotaSpec{ScopeSelector: &corev1.ScopeSelector{
			MatchExpressions: []corev1.ScopedResourceSelectorRequirement{{
				ScopeName: corev1.ResourceQuotaScopePriorityClass, Operator: op, Values: values,
			}},
		}}
	}
	scopes := func(names ...corev1.ResourceQuotaScope) corev1.ResourceQuotaSpec {
		return corev1.ResourceQuotaSpec{Scopes: names}
	}

	deadline := int64(0)
	memory := corev1.ResourceList{"memory": resource.MustParse("1Mi")}
	storage := corev1.ResourceList{"ephemeral-storage": resource.MustParse("1Mi")}

	plain := newQuotaPod("plain", "")
	limited := newQuotaPod("limited", "")
	limited.Spec.Containers[0].Resources.Limits = storage
	limited.Spec.ActiveDeadlineSeconds = &deadline
	initRequest := newQuotaPod("init-request", "")
	initRequest.Spec.InitContainers = []corev1.Container{{
		Name: "init", Image: "busybox", Resources: corev1.ResourceRequirements{Requests: memory},
	}}
	initRequest.Spec.PriorityClassName = "high"
	low := newQuotaPod("low", "")
	low.Spec.PriorityClassName = "low"

	tests := []struct {
		name string
		spec corev1.ResourceQuotaSpec
		used string
	}{
		{"none", corev1.ResourceQuotaSpec{}, "5"},
		{"BestEffort", scopes(corev1.ResourceQuotaScopeBestEffort), "4"},
		{"NotBestEffort", scopes(corev1.ResourceQuotaScopeNotBestEffort), "1"},
		{"Terminating", scopes(corev1.ResourceQuotaScopeTerminating), "1"},
		{"NotTerminating", scopes(corev1.ResourceQuotaScopeNotTerminating), "4"},
		{"every scope must match", scopes(corev1.ResourceQuotaScopeNotBestEffort, corev1.ResourceQuotaScopeNotTerminating), "1"},
		{"PriorityClass in scopes", scopes(corev1.ResourceQuotaScopePriorityClass), "2"},
		{"PriorityClass In", selector(corev1.ScopeSelectorOpIn, "high", "other"), "1"},
		{"PriorityClass NotIn", selector(corev1.ScopeSelectorOpNotIn, "high"), "4"},
		{"PriorityClass Exists", selector(corev1.ScopeSelectorOpExists), "2"},
		{"PriorityClass DoesNotExist", selector(corev1.ScopeSelectorOpDoesNotExist), "3"},
		{"CrossNamespacePodAffinity", corev1.ResourceQuotaSpec{ScopeSelector: &corev1.ScopeSelector{
			MatchExpressions: []corev1.ScopedResourceSelectorRequirement{{
				ScopeName: corev1.ResourceQuotaScopeCrossNamespacePodAffinity,
				Operator:  corev1.ScopeSelectorOpExists,
			}},
		}}, "1"},
	}

	across := newQuotaPod("across", "")
	across.Spec.Affinity = &corev1.Affinity{PodAntiAffinity: &corev1.PodAntiAffinity{
		RequiredDuringSchedulingIgnoredDuringExecution: []corev1.PodAffinityTerm{{
			TopologyKey: "kubernetes.io/hostname", Namespaces: []string{"other"},
		}},
	}}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			base, cleanup := newFixture(t)
			t.Cleanup(cleanup)

			for _, pod := range []*corev1.Pod{plain, limited, initRequest, low, across} {
				createObject(t, base+podsPath, pod)
			}

			quota := newQuota(nil)
			quota.Spec = tc.spec
			quota.Spec.Hard = corev1.ResourceList{"pods": resource.MustParse("9")}

			createObject(t, base+quotasPath, quota)
			wantQuotaStatus(t, base,
				map[corev1.ResourceName]string{"pods": "9"},
				map[corev1.ResourceName]string{"pods": tc.used})
		})
	}
}

// TestResourceQuota_EndpointsCounted pins that a quota counts the Endpoints
// object each Service has, under both key forms, as Services come and go.
func TestResourceQuota_EndpointsCounted(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	servicesURL := base + "/api/v1/namespaces/default/services"
	service := func(name string) *corev1.Service {
		return &corev1.Service{
			TypeMeta:   metav1.TypeMeta{Kind: "Service", APIVersion: "v1"},
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 80}}},
		}
	}
	hard := map[corev1.ResourceName]string{"count/endpoints": "5", "endpoints": "5"}

	createObject(t, servicesURL, service("web"))
	createObject(t, base+quotasPath, newQuota(corev1.ResourceList{
		"count/endpoints": resource.MustParse("5"), "endpoints": resource.MustParse("5"),
	}))
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{"count/endpoints": "1", "endpoints": "1"})

	createObject(t, servicesURL, service("api"))
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{"count/endpoints": "2", "endpoints": "2"})

	resp := do(t, http.MethodDelete, servicesURL+"/web", nil)
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE service: got %d, want 200", resp.StatusCode)
	}

	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{"count/endpoints": "1", "endpoints": "1"})
}

// TestResourceQuota_ClientGo drives the quota flow with client-go: status is
// filled after a create, an update and a patch, and a completed Job's pod
// leaves room for a new pod under pods=1.
func TestResourceQuota_ClientGo(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	quotas := f.cs.CoreV1().ResourceQuotas("default")
	pods := f.cs.CoreV1().Pods("default")

	wantStatus := func(hard, used map[corev1.ResourceName]int64) {
		t.Helper()

		got, err := quotas.Get(ctx, "q", metav1.GetOptions{})
		require.NoError(t, err)
		assert.Equal(t, hard, quantityValues(got.Status.Hard), "status.hard")
		assert.Equal(t, used, quantityValues(got.Status.Used), "status.used")
	}

	_, err := f.cs.CoreV1().ConfigMaps("default").Create(ctx, newConfigMap("existing"), metav1.CreateOptions{})
	require.NoError(t, err)

	quota, err := quotas.Create(ctx, newQuota(corev1.ResourceList{"configmaps": resource.MustParse("3")}), metav1.CreateOptions{})
	require.NoError(t, err)
	wantStatus(map[corev1.ResourceName]int64{"configmaps": 3}, map[corev1.ResourceName]int64{"configmaps": 1})

	quota.Spec.Hard = corev1.ResourceList{"configmaps": resource.MustParse("4"), "secrets": resource.MustParse("2")}
	_, err = quotas.Update(ctx, quota, metav1.UpdateOptions{})
	require.NoError(t, err)
	wantStatus(map[corev1.ResourceName]int64{"configmaps": 4, "secrets": 2},
		map[corev1.ResourceName]int64{"configmaps": 1, "secrets": 0})

	_, err = quotas.Patch(ctx, "q", types.MergePatchType,
		[]byte(`{"spec":{"hard":{"configmaps":null,"secrets":null,"pods":"1"}}}`), metav1.PatchOptions{})
	require.NoError(t, err)
	wantStatus(map[corev1.ResourceName]int64{"pods": 1}, map[corev1.ResourceName]int64{"pods": 0})

	_, err = f.cs.BatchV1().Jobs("default").Create(ctx, &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "once"},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyNever,
			Containers:    []corev1.Container{{Name: "app", Image: "busybox:1.36"}},
		}}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	finished := f.pods(t)
	require.Len(t, finished, 1)
	require.Equal(t, corev1.PodSucceeded, finished[0].Status.Phase)

	_, err = pods.Create(ctx, newQuotaPod("web-1", ""), metav1.CreateOptions{})
	require.NoError(t, err, "a finished pod must not use up pods=1")
	wantStatus(map[corev1.ResourceName]int64{"pods": 1}, map[corev1.ResourceName]int64{"pods": 1})

	_, err = pods.Create(ctx, newQuotaPod("web-2", ""), metav1.CreateOptions{})
	require.True(t, apierrors.IsForbidden(err), "second running pod: got %v, want Forbidden", err)
}

// TestResourceQuota_ClientGoPodFinished pins that client-go reads the refreshed
// used count right after it patches a running Pod to Succeeded.
func TestResourceQuota_ClientGoPodFinished(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	quotas := f.cs.CoreV1().ResourceQuotas("default")
	pods := f.cs.CoreV1().Pods("default")

	wantUsed := func(want int64) {
		t.Helper()

		got, err := quotas.Get(ctx, "q", metav1.GetOptions{})
		require.NoError(t, err)
		assert.Equal(t, map[corev1.ResourceName]int64{"pods": 1}, quantityValues(got.Status.Hard), "status.hard")
		assert.Equal(t, map[corev1.ResourceName]int64{"pods": want}, quantityValues(got.Status.Used), "status.used")
	}

	_, err := quotas.Create(ctx, newQuota(corev1.ResourceList{"pods": resource.MustParse("1")}), metav1.CreateOptions{})
	require.NoError(t, err)

	_, err = pods.Create(ctx, newQuotaPod("web-1", ""), metav1.CreateOptions{})
	require.NoError(t, err)
	wantUsed(1)

	patched, err := pods.Patch(ctx, "web-1", types.MergePatchType,
		[]byte(`{"status":{"phase":"Succeeded"}}`), metav1.PatchOptions{})
	require.NoError(t, err)
	require.Equal(t, corev1.PodSucceeded, patched.Status.Phase)
	wantUsed(0)
}

func quantityValues(list corev1.ResourceList) map[corev1.ResourceName]int64 {
	out := make(map[corev1.ResourceName]int64, len(list))
	for name, q := range list {
		out[name] = q.Value()
	}

	return out
}

func newResourcePod(name string, req, lim corev1.ResourceList) *corev1.Pod {
	return &corev1.Pod{
		TypeMeta:   metav1.TypeMeta{Kind: "Pod", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name:  "app",
			Image: "nginx:1.27",
			Resources: corev1.ResourceRequirements{
				Requests: req,
				Limits:   lim,
			},
		}}},
	}
}

func newPVC(name, storageClass, storage string) *corev1.PersistentVolumeClaim {
	pvc := &corev1.PersistentVolumeClaim{
		TypeMeta:   metav1.TypeMeta{Kind: "PersistentVolumeClaim", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{Name: name},
	}

	if storageClass != "" {
		sc := storageClass
		pvc.Spec.StorageClassName = &sc
	}

	if storage != "" {
		pvc.Spec.Resources.Requests = corev1.ResourceList{
			corev1.ResourceStorage: resource.MustParse(storage),
		}
	}

	return pvc
}

func wantForbiddenMsg(t *testing.T, url string, obj any, wantSubstr string) {
	t.Helper()

	resp := do(t, http.MethodPost, url, mustJSON(t, obj))
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("POST %s: got %d, want 403", url, resp.StatusCode)
	}

	var status metav1.Status
	mustDecode(t, resp.Body, &status)

	if status.Reason != metav1.StatusReasonForbidden {
		t.Fatalf("reason: got %q, want Forbidden", status.Reason)
	}

	if !strings.Contains(status.Message, wantSubstr) {
		t.Fatalf("message: got %q, want substring %q", status.Message, wantSubstr)
	}
}

// TestResourceQuota_ComputeEnforcedAndReleased covers issue #2407: status.hard
// and status.used are populated for compute limits, oversize and unspecified
// pods are refused with 403, pods accumulate across creates, and deletion or
// completion frees usage.
func TestResourceQuota_ComputeEnforcedAndReleased(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	hard := map[corev1.ResourceName]string{"requests.cpu": "1", "limits.memory": "1Gi"}
	createObject(t, base+quotasPath, newQuota(corev1.ResourceList{
		"requests.cpu":  resource.MustParse("1"),
		"limits.memory": resource.MustParse("1Gi"),
	}))
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{"requests.cpu": "0", "limits.memory": "0"})

	big := newResourcePod("big",
		corev1.ResourceList{"cpu": resource.MustParse("8")},
		corev1.ResourceList{"cpu": resource.MustParse("8"), "memory": resource.MustParse("8Gi")},
	)
	wantForbiddenMsg(t, base+podsPath, big, "exceeded quota: q, requested: limits.memory=8Gi,requests.cpu=8")
	wantForbiddenMsg(t, base+podsPath, newQuotaPod("none", ""), "must specify limits.memory,requests.cpu")
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{"requests.cpu": "0", "limits.memory": "0"})

	halfReq := corev1.ResourceList{"cpu": resource.MustParse("500m")}
	halfLim := corev1.ResourceList{"memory": resource.MustParse("512Mi")}
	createObject(t, base+podsPath, newResourcePod("p1", halfReq, halfLim))
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{"requests.cpu": "500m", "limits.memory": "512Mi"})

	// Dry-run of an allowed pod must not mutate status.used; over-limit dry-run returns 403.
	resp := do(t, http.MethodPost, base+podsPath+"?dryRun=All", mustJSON(t, newResourcePod("dry", halfReq, halfLim)))
	resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{"requests.cpu": "500m", "limits.memory": "512Mi"})
	wantForbiddenMsg(t, base+podsPath+"?dryRun=All", big, "exceeded quota: q")

	createObject(t, base+podsPath, newResourcePod("p2", halfReq, halfLim))
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{"requests.cpu": "1", "limits.memory": "1Gi"})

	extra := newResourcePod("p3", corev1.ResourceList{"cpu": resource.MustParse("100m")},
		corev1.ResourceList{"memory": resource.MustParse("64Mi")})
	wantForbiddenMsg(t, base+podsPath, extra, "exceeded quota: q")

	// Deleting p1 releases its compute usage and makes room for another pod.
	resp = do(t, http.MethodDelete, base+podsPath+"/p1", nil)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{"requests.cpu": "500m", "limits.memory": "512Mi"})

	createObject(t, base+podsPath, extra)
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{"requests.cpu": "600m", "limits.memory": "576Mi"})
}

func TestResourceQuota_ComputeKeysAliasesAndContainers(t *testing.T) {
	cases := []struct {
		name string
		hard corev1.ResourceList
		pod  *corev1.Pod
		want string
		used map[corev1.ResourceName]string
	}{
		{
			name: "legacy cpu and memory aliases",
			hard: corev1.ResourceList{"cpu": resource.MustParse("1"), "memory": resource.MustParse("1Gi")},
			pod:  newResourcePod("a", corev1.ResourceList{"cpu": resource.MustParse("250m"), "memory": resource.MustParse("256Mi")}, nil),
			used: map[corev1.ResourceName]string{"cpu": "250m", "memory": "256Mi"},
		},
		{
			name: "implicit request from limit",
			hard: corev1.ResourceList{"requests.cpu": resource.MustParse("1")},
			pod:  newResourcePod("b", nil, corev1.ResourceList{"cpu": resource.MustParse("400m")}),
			used: map[corev1.ResourceName]string{"requests.cpu": "400m"},
		},
		{
			name: "limits.cpu requires explicit limit",
			hard: corev1.ResourceList{"limits.cpu": resource.MustParse("1")},
			pod:  newResourcePod("c", corev1.ResourceList{"cpu": resource.MustParse("200m")}, nil),
			want: "must specify limits.cpu",
		},
		{
			name: "limits.cpu and requests.memory enforced",
			hard: corev1.ResourceList{"limits.cpu": resource.MustParse("2"), "requests.memory": resource.MustParse("1Gi")},
			pod:  newResourcePod("d", corev1.ResourceList{"memory": resource.MustParse("256Mi")}, corev1.ResourceList{"cpu": resource.MustParse("500m")}),
			used: map[corev1.ResourceName]string{"limits.cpu": "500m", "requests.memory": "256Mi"},
		},
		{
			name: "multi-container sums app containers",
			hard: corev1.ResourceList{"requests.cpu": resource.MustParse("1")},
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "multi"},
				Spec: corev1.PodSpec{Containers: []corev1.Container{
					{Name: "c1", Image: "nginx", Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{"cpu": resource.MustParse("300m")}}},
					{Name: "c2", Image: "nginx", Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{"cpu": resource.MustParse("400m")}}},
				}},
			},
			used: map[corev1.ResourceName]string{"requests.cpu": "700m"},
		},
		{
			name: "missing resource on second container refused",
			hard: corev1.ResourceList{"requests.cpu": resource.MustParse("1")},
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "miss-second"},
				Spec: corev1.PodSpec{Containers: []corev1.Container{
					{Name: "c1", Image: "nginx", Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{"cpu": resource.MustParse("300m")}}},
					{Name: "c2", Image: "nginx"},
				}},
			},
			want: "must specify requests.cpu",
		},
		{
			name: "regular init container uses max",
			hard: corev1.ResourceList{"requests.cpu": resource.MustParse("2")},
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "init-max"},
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{
						{Name: "i1", Image: "busybox", Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{"cpu": resource.MustParse("900m")}}},
					},
					Containers: []corev1.Container{
						{Name: "c1", Image: "nginx", Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{"cpu": resource.MustParse("300m")}}},
					},
				},
			},
			used: map[corev1.ResourceName]string{"requests.cpu": "900m"},
		},
		{
			name: "sidecar init container adds to app sum",
			hard: corev1.ResourceList{"requests.cpu": resource.MustParse("2")},
			pod: func() *corev1.Pod {
				always := corev1.ContainerRestartPolicyAlways

				return &corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{Name: "sidecar"},
					Spec: corev1.PodSpec{
						InitContainers: []corev1.Container{{
							Name: "sidecar", Image: "envoy", RestartPolicy: &always,
							Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{"cpu": resource.MustParse("400m")}},
						}},
						Containers: []corev1.Container{{
							Name: "c1", Image: "nginx",
							Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{"cpu": resource.MustParse("300m")}},
						}},
					},
				}
			}(),
			used: map[corev1.ResourceName]string{"requests.cpu": "700m"},
		},
		{
			name: "sidecar before regular init container adds running sidecar",
			hard: corev1.ResourceList{"requests.cpu": resource.MustParse("4")},
			pod: func() *corev1.Pod {
				always := corev1.ContainerRestartPolicyAlways

				return &corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{Name: "sidecar-then-init"},
					Spec: corev1.PodSpec{
						InitContainers: []corev1.Container{
							{
								Name: "sidecar", Image: "envoy", RestartPolicy: &always,
								Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{"cpu": resource.MustParse("1")}},
							},
							{
								Name: "init", Image: "busybox",
								Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{"cpu": resource.MustParse("2")}},
							},
						},
						Containers: []corev1.Container{{
							Name: "app", Image: "nginx",
							Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{"cpu": resource.MustParse("1")}},
						}},
					},
				}
			}(),
			used: map[corev1.ResourceName]string{"requests.cpu": "3"},
		},
		{
			name: "sidecar before regular init container refused at limit 2",
			hard: corev1.ResourceList{"requests.cpu": resource.MustParse("2")},
			pod: func() *corev1.Pod {
				always := corev1.ContainerRestartPolicyAlways

				return &corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{Name: "sidecar-then-init-refused"},
					Spec: corev1.PodSpec{
						InitContainers: []corev1.Container{
							{
								Name: "sidecar", Image: "envoy", RestartPolicy: &always,
								Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{"cpu": resource.MustParse("1")}},
							},
							{
								Name: "init", Image: "busybox",
								Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{"cpu": resource.MustParse("2")}},
							},
						},
						Containers: []corev1.Container{{
							Name: "app", Image: "nginx",
							Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{"cpu": resource.MustParse("1")}},
						}},
					},
				}
			}(),
			want: "exceeded quota: q, requested: requests.cpu=3",
		},
		{
			name: "regular init container before sidecar uses max",
			hard: corev1.ResourceList{"requests.cpu": resource.MustParse("4")},
			pod: func() *corev1.Pod {
				always := corev1.ContainerRestartPolicyAlways

				return &corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{Name: "init-then-sidecar"},
					Spec: corev1.PodSpec{
						InitContainers: []corev1.Container{
							{
								Name: "init", Image: "busybox",
								Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{"cpu": resource.MustParse("2")}},
							},
							{
								Name: "sidecar", Image: "envoy", RestartPolicy: &always,
								Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{"cpu": resource.MustParse("1")}},
							},
						},
						Containers: []corev1.Container{{
							Name: "app", Image: "nginx",
							Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{"cpu": resource.MustParse("1")}},
						}},
					},
				}
			}(),
			used: map[corev1.ResourceName]string{"requests.cpu": "2"},
		},
		{
			name: "pod-level spec.resources wins",
			hard: corev1.ResourceList{"requests.cpu": resource.MustParse("2")},
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "pod-level"},
				Spec: corev1.PodSpec{
					Resources:  &corev1.ResourceRequirements{Requests: corev1.ResourceList{"cpu": resource.MustParse("600m")}},
					Containers: []corev1.Container{{Name: "c1", Image: "nginx"}},
				},
			},
			used: map[corev1.ResourceName]string{"requests.cpu": "600m"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base, cleanup := newFixture(t)
			t.Cleanup(cleanup)

			createObject(t, base+quotasPath, newQuota(tc.hard))

			if tc.want != "" {
				wantForbiddenMsg(t, base+podsPath, tc.pod, tc.want)
				return
			}

			createObject(t, base+podsPath, tc.pod)

			wantHard := make(map[corev1.ResourceName]string, len(tc.hard))
			for k, v := range tc.hard {
				wantHard[k] = v.String()
			}

			wantQuotaStatus(t, base, wantHard, tc.used)
		})
	}
}

func TestResourceQuota_LimitRangeScopeAndPhaseRelease(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	quotas := f.cs.CoreV1().ResourceQuotas("default")
	pods := f.cs.CoreV1().Pods("default")

	// LimitRange defaults allow an unspecified pod to satisfy compute quotas.
	_, err := f.cs.CoreV1().LimitRanges("default").Create(ctx, &corev1.LimitRange{
		ObjectMeta: metav1.ObjectMeta{Name: "lr"},
		Spec: corev1.LimitRangeSpec{Limits: []corev1.LimitRangeItem{{
			Type:           corev1.LimitTypeContainer,
			DefaultRequest: corev1.ResourceList{"cpu": resource.MustParse("200m")},
			Default:        corev1.ResourceList{"memory": resource.MustParse("256Mi")},
		}}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	_, err = quotas.Create(ctx, newQuota(corev1.ResourceList{
		"requests.cpu":  resource.MustParse("2"),
		"limits.memory": resource.MustParse("1Gi"),
	}), metav1.CreateOptions{})
	require.NoError(t, err)

	_, err = pods.Create(ctx, newQuotaPod("defaulted", ""), metav1.CreateOptions{})
	require.NoError(t, err)

	got, err := quotas.Get(ctx, "q", metav1.GetOptions{})
	require.NoError(t, err)

	usedCPU := got.Status.Used[corev1.ResourceName("requests.cpu")]
	usedMem := got.Status.Used[corev1.ResourceName("limits.memory")]
	assert.Equal(t, "200m", usedCPU.String())
	assert.Equal(t, "256Mi", usedMem.String())

	// Transitioning to Succeeded releases compute usage.
	_, err = pods.Patch(ctx, "defaulted", types.MergePatchType,
		[]byte(`{"status":{"phase":"Succeeded"}}`), metav1.PatchOptions{})
	require.NoError(t, err)

	got, err = quotas.Get(ctx, "q", metav1.GetOptions{})
	require.NoError(t, err)

	usedCPU = got.Status.Used[corev1.ResourceName("requests.cpu")]
	usedMem = got.Status.Used[corev1.ResourceName("limits.memory")]
	assert.Equal(t, "0", usedCPU.String())
	assert.Equal(t, "0", usedMem.String())

	// Scoped compute quota counts only matching pods.
	_, err = quotas.Create(ctx, &corev1.ResourceQuota{
		ObjectMeta: metav1.ObjectMeta{Name: "term-q"},
		Spec: corev1.ResourceQuotaSpec{
			Scopes: []corev1.ResourceQuotaScope{corev1.ResourceQuotaScopeTerminating},
			Hard:   corev1.ResourceList{"requests.cpu": resource.MustParse("500m")},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	// Non-terminating pod passes even though it requests more than term-q allows.
	_, err = pods.Create(ctx, newResourcePod("long", corev1.ResourceList{"cpu": resource.MustParse("800m")},
		corev1.ResourceList{"memory": resource.MustParse("128Mi")}), metav1.CreateOptions{})
	require.NoError(t, err)

	termQ, err := quotas.Get(ctx, "term-q", metav1.GetOptions{})
	require.NoError(t, err)

	termCPU := termQ.Status.Used[corev1.ResourceName("requests.cpu")]
	assert.Equal(t, "0", termCPU.String())

	deadline := int64(30)
	termPod := newResourcePod("short", corev1.ResourceList{"cpu": resource.MustParse("800m")},
		corev1.ResourceList{"memory": resource.MustParse("128Mi")})
	termPod.Spec.ActiveDeadlineSeconds = &deadline

	_, err = pods.Create(ctx, termPod, metav1.CreateOptions{})
	require.True(t, apierrors.IsForbidden(err))
	assert.Contains(t, err.Error(), "exceeded quota: term-q")
}

func TestResourceQuota_MultiQuotaAtomicityAndPreexisting(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	// Pre-existing pod is reflected immediately when quota is created.
	createObject(t, base+podsPath, newResourcePod("existing",
		corev1.ResourceList{"cpu": resource.MustParse("250m")},
		corev1.ResourceList{"memory": resource.MustParse("256Mi")}))

	createObject(t, base+quotasPath, newQuota(corev1.ResourceList{
		"pods":          resource.MustParse("5"),
		"requests.cpu":  resource.MustParse("1"),
		"limits.memory": resource.MustParse("1Gi"),
	}))
	createObject(t, base+quotasPath, &corev1.ResourceQuota{
		TypeMeta:   metav1.TypeMeta{Kind: "ResourceQuota", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{Name: "tight-mem"},
		Spec:       corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{"limits.memory": resource.MustParse("512Mi")}},
	})

	wantQuotaStatus(t, base,
		map[corev1.ResourceName]string{"pods": "5", "requests.cpu": "1", "limits.memory": "1Gi"},
		map[corev1.ResourceName]string{"pods": "1", "requests.cpu": "250m", "limits.memory": "256Mi"})

	// Pod fits q but exceeds tight-mem: refused, and q stays unchanged.
	wantForbiddenMsg(t, base+podsPath, newResourcePod("too-big-mem",
		corev1.ResourceList{"cpu": resource.MustParse("100m")},
		corev1.ResourceList{"memory": resource.MustParse("512Mi")}), "exceeded quota: tight-mem")

	wantQuotaStatus(t, base,
		map[corev1.ResourceName]string{"pods": "5", "requests.cpu": "1", "limits.memory": "1Gi"},
		map[corev1.ResourceName]string{"pods": "1", "requests.cpu": "250m", "limits.memory": "256Mi"})
}

func TestResourceQuota_PVCStorageAndStorageClass(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	const pvcsURL = "/api/v1/namespaces/default/persistentvolumeclaims"

	// Pre-existing PVC appears in quota status immediately on creation.
	createObject(t, base+pvcsURL, newPVC("old", "fast", "2Gi"))

	hard := map[corev1.ResourceName]string{
		"requests.storage": "10Gi",
		"fast.storageclass.storage.k8s.io/requests.storage":       "5Gi",
		"fast.storageclass.storage.k8s.io/persistentvolumeclaims": "2",
	}
	createObject(t, base+quotasPath, newQuota(corev1.ResourceList{
		"requests.storage": resource.MustParse("10Gi"),
		"fast.storageclass.storage.k8s.io/requests.storage":       resource.MustParse("5Gi"),
		"fast.storageclass.storage.k8s.io/persistentvolumeclaims": resource.MustParse("2"),
	}))
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{
		"requests.storage": "2Gi",
		"fast.storageclass.storage.k8s.io/requests.storage":       "2Gi",
		"fast.storageclass.storage.k8s.io/persistentvolumeclaims": "1",
	})

	// Missing storage request is refused.
	wantForbiddenMsg(t, base+pvcsURL, newPVC("nostorage", "fast", ""), "must specify")

	// Valid slow PVC counts against global requests.storage only.
	createObject(t, base+pvcsURL, newPVC("slow-1", "slow", "4Gi"))
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{
		"requests.storage": "6Gi",
		"fast.storageclass.storage.k8s.io/requests.storage":       "2Gi",
		"fast.storageclass.storage.k8s.io/persistentvolumeclaims": "1",
	})

	// Fast PVC exceeding storage-class limit is refused.
	wantForbiddenMsg(t, base+pvcsURL, newPVC("fast-big", "fast", "4Gi"),
		"exceeded quota: q, requested: fast.storageclass.storage.k8s.io/requests.storage=4Gi")

	// Global requests.storage exceeded is refused.
	wantForbiddenMsg(t, base+pvcsURL, newPVC("slow-big", "slow", "5Gi"),
		"exceeded quota: q, requested: requests.storage=5Gi")

	// Resize within quota succeeds; resize over quota fails.
	resp := do(t, http.MethodPut, base+pvcsURL+"/slow-1", mustJSON(t, newPVC("slow-1", "slow", "6Gi")))
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{
		"requests.storage": "8Gi",
		"fast.storageclass.storage.k8s.io/requests.storage":       "2Gi",
		"fast.storageclass.storage.k8s.io/persistentvolumeclaims": "1",
	})

	resp = do(t, http.MethodPut, base+pvcsURL+"/slow-1", mustJSON(t, newPVC("slow-1", "slow", "9Gi")))
	require.Equal(t, http.StatusForbidden, resp.StatusCode)

	var denied metav1.Status
	mustDecode(t, resp.Body, &denied)
	resp.Body.Close()
	assert.Equal(t, metav1.StatusReasonForbidden, denied.Reason)
	assert.Contains(t, denied.Message, "exceeded quota: q")

	// Refused resize leaves stored PVC size and quota usage unchanged.
	resp = do(t, http.MethodGet, base+pvcsURL+"/slow-1", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var slowPVC corev1.PersistentVolumeClaim
	mustDecode(t, resp.Body, &slowPVC)
	resp.Body.Close()

	slowStorage := slowPVC.Spec.Resources.Requests[corev1.ResourceStorage]
	assert.Equal(t, "6Gi", slowStorage.String())
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{
		"requests.storage": "8Gi",
		"fast.storageclass.storage.k8s.io/requests.storage":       "2Gi",
		"fast.storageclass.storage.k8s.io/persistentvolumeclaims": "1",
	})

	// Deleting slow-1 frees storage usage.
	resp = do(t, http.MethodDelete, base+pvcsURL+"/slow-1", nil)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{
		"requests.storage": "2Gi",
		"fast.storageclass.storage.k8s.io/requests.storage":       "2Gi",
		"fast.storageclass.storage.k8s.io/persistentvolumeclaims": "1",
	})
}

func TestResourceQuota_PVCBetaStorageClassAnnotation(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	const (
		pvcsURL        = "/api/v1/namespaces/default/persistentvolumeclaims"
		fastStorageKey = corev1.ResourceName("fast.storageclass.storage.k8s.io/requests.storage")
		fastPVCsKey    = corev1.ResourceName("fast.storageclass.storage.k8s.io/persistentvolumeclaims")
	)

	hard := map[corev1.ResourceName]string{
		fastStorageKey: "5Gi",
		fastPVCsKey:    "2",
	}
	createObject(t, base+quotasPath, newQuota(corev1.ResourceList{
		fastStorageKey: resource.MustParse("5Gi"),
		fastPVCsKey:    resource.MustParse("2"),
	}))

	// Beta annotation alone counts against the fast storage-class quota.
	betaOnly := newPVC("beta-only", "", "3Gi")
	betaOnly.Annotations = map[string]string{corev1.BetaStorageClassAnnotation: "fast"}
	createObject(t, base+pvcsURL, betaOnly)
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{
		fastStorageKey: "3Gi",
		fastPVCsKey:    "1",
	})

	// Beta annotation takes precedence over spec.storageClassName.
	betaOverrides := newPVC("beta-overrides-spec", "slow", "3Gi")
	betaOverrides.Annotations = map[string]string{corev1.BetaStorageClassAnnotation: "fast"}
	wantForbiddenMsg(t, base+pvcsURL, betaOverrides,
		"exceeded quota: q, requested: fast.storageclass.storage.k8s.io/requests.storage=3Gi")

	// Resizing beta-only over the fast class quota is refused.
	betaResized := newPVC("beta-only", "", "6Gi")
	betaResized.Annotations = map[string]string{corev1.BetaStorageClassAnnotation: "fast"}

	resp := do(t, http.MethodPut, base+pvcsURL+"/beta-only", mustJSON(t, betaResized))
	require.Equal(t, http.StatusForbidden, resp.StatusCode)

	var denied metav1.Status
	mustDecode(t, resp.Body, &denied)
	resp.Body.Close()
	assert.Equal(t, metav1.StatusReasonForbidden, denied.Reason)
	assert.Contains(t, denied.Message, "exceeded quota: q")

	// Empty beta annotation overrides spec.storageClassName (matches Kubernetes helper.GetPersistentVolumeClaimClass).
	betaEmpty := newPVC("beta-empty-overrides-spec", "fast", "3Gi")
	betaEmpty.Annotations = map[string]string{corev1.BetaStorageClassAnnotation: ""}
	createObject(t, base+pvcsURL, betaEmpty)
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{
		fastStorageKey: "3Gi",
		fastPVCsKey:    "1",
	})

	// Updating an existing PVC's beta storage-class annotation to move it into another class is refused.
	createObject(t, base+pvcsURL, newPVC("slow-pvc", "slow", "3Gi"))

	moved := newPVC("slow-pvc", "slow", "3Gi")
	moved.Annotations = map[string]string{corev1.BetaStorageClassAnnotation: "fast"}

	resp = do(t, http.MethodPut, base+pvcsURL+"/slow-pvc", mustJSON(t, moved))
	require.Equal(t, http.StatusUnprocessableEntity, resp.StatusCode)

	var invalid metav1.Status
	mustDecode(t, resp.Body, &invalid)
	resp.Body.Close()
	assert.Equal(t, metav1.StatusReasonInvalid, invalid.Reason)
	assert.Contains(t, invalid.Message, "immutable")

	resp = do(t, http.MethodGet, base+pvcsURL+"/slow-pvc", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var unchanged corev1.PersistentVolumeClaim
	mustDecode(t, resp.Body, &unchanged)
	resp.Body.Close()
	assert.Empty(t, unchanged.Annotations[corev1.BetaStorageClassAnnotation])
	require.NotNil(t, unchanged.Spec.StorageClassName)
	assert.Equal(t, "slow", *unchanged.Spec.StorageClassName)
	wantQuotaStatus(t, base, hard, map[corev1.ResourceName]string{
		fastStorageKey: "3Gi",
		fastPVCsKey:    "1",
	})
}

func TestResourceQuota_ClientGoPVCExpansion(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	quotas := f.cs.CoreV1().ResourceQuotas("default")
	pvcs := f.cs.CoreV1().PersistentVolumeClaims("default")

	const scKey = corev1.ResourceName("fast.storageclass.storage.k8s.io/requests.storage")

	_, err := quotas.Create(ctx, newQuota(corev1.ResourceList{
		"requests.storage": resource.MustParse("10Gi"),
		scKey:              resource.MustParse("5Gi"),
	}), metav1.CreateOptions{})
	require.NoError(t, err)

	created, err := pvcs.Create(ctx, newPVC("data", "fast", "3Gi"), metav1.CreateOptions{})
	require.NoError(t, err)

	created.Spec.Resources.Requests[corev1.ResourceStorage] = resource.MustParse("4Gi")
	updated, err := pvcs.Update(ctx, created, metav1.UpdateOptions{})
	require.NoError(t, err)

	q, err := quotas.Get(ctx, "q", metav1.GetOptions{})
	require.NoError(t, err)
	usedGlobal := q.Status.Used[corev1.ResourceName("requests.storage")]
	usedSC := q.Status.Used[scKey]
	assert.Equal(t, "4Gi", usedGlobal.String())
	assert.Equal(t, "4Gi", usedSC.String())

	updated.Spec.Resources.Requests[corev1.ResourceStorage] = resource.MustParse("6Gi")
	_, err = pvcs.Update(ctx, updated, metav1.UpdateOptions{})
	require.True(t, apierrors.IsForbidden(err))
	assert.Contains(t, err.Error(), "exceeded quota: q")

	still, err := pvcs.Get(ctx, "data", metav1.GetOptions{})
	require.NoError(t, err)
	stillSize := still.Spec.Resources.Requests[corev1.ResourceStorage]
	assert.Equal(t, "4Gi", stillSize.String())

	q, err = quotas.Get(ctx, "q", metav1.GetOptions{})
	require.NoError(t, err)
	usedGlobal = q.Status.Used[corev1.ResourceName("requests.storage")]
	usedSC = q.Status.Used[scKey]
	assert.Equal(t, "4Gi", usedGlobal.String())
	assert.Equal(t, "4Gi", usedSC.String())

	require.NoError(t, pvcs.Delete(ctx, "data", metav1.DeleteOptions{}))

	q, err = quotas.Get(ctx, "q", metav1.GetOptions{})
	require.NoError(t, err)
	usedGlobal = q.Status.Used[corev1.ResourceName("requests.storage")]
	usedSC = q.Status.Used[scKey]
	assert.Equal(t, "0", usedGlobal.String())
	assert.Equal(t, "0", usedSC.String())
}

func TestResourceQuota_DirectProviderAndSnapshotRestore(t *testing.T) {
	ctx := t.Context()
	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterCluster()
	require.True(t, api.SetClusterOwner(uid, k8sdriver.DistributionGKE, "quota-snap"))

	mustMarshal := func(v any) []byte {
		b, err := json.Marshal(v)
		require.NoError(t, err)

		return b
	}

	_, err := api.Do(ctx, uid, kubernetes.Request{
		Verb: kubernetes.VerbCreate, Version: "v1", Resource: "pods", Namespace: "default",
		Body: mustMarshal(newResourcePod("live", corev1.ResourceList{"cpu": resource.MustParse("300m")}, nil)),
	})
	require.NoError(t, err)

	_, err = api.Do(ctx, uid, kubernetes.Request{
		Verb: kubernetes.VerbCreate, Version: "v1", Resource: "resourcequotas", Namespace: "default",
		Body: mustMarshal(newQuota(corev1.ResourceList{
			"requests.cpu":     resource.MustParse("1"),
			"requests.storage": resource.MustParse("5Gi"),
		})),
	})
	require.NoError(t, err)

	_, err = api.Do(ctx, uid, kubernetes.Request{
		Verb: kubernetes.VerbCreate, Version: "v1", Resource: "pods", Namespace: "default",
		Body: mustMarshal(newResourcePod("too-big", corev1.ResourceList{"cpu": resource.MustParse("800m")}, nil)),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeded quota: q")

	_, err = api.Do(ctx, uid, kubernetes.Request{
		Verb: kubernetes.VerbCreate, Version: "v1", Resource: "persistentvolumeclaims", Namespace: "default",
		Body: mustMarshal(newPVC("pvc-1", "fast", "2Gi")),
	})
	require.NoError(t, err)

	// Simulate an older snapshot whose quota status.used omitted compute/storage entries.
	snap, err := snapshottest.Take(ctx, api, snapshot.Options{})
	require.NoError(t, err)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(snap.State, &raw))
	clusters := raw["clusters"].(map[string]any)
	cluster := clusters[uid].(map[string]any)
	reg := cluster["registry"].(map[string]any)
	rqStore := reg["/v1/resourcequotas"].(map[string]any)
	items := rqStore["items"].(map[string]any)
	rq := items["default/q"].(map[string]any)
	rq["status"] = map[string]any{"hard": map[string]any{"requests.cpu": "1", "requests.storage": "5Gi"}, "used": map[string]any{}}

	patchedSnap, err := json.Marshal(raw)
	require.NoError(t, err)
	snap.State = patchedSnap

	restored := kubernetes.NewAPIServer()
	require.NoError(t, restored.Restore(ctx, snap))

	res, err := restored.Do(ctx, uid, kubernetes.Request{
		Verb: kubernetes.VerbGet, Version: "v1", Resource: "resourcequotas", Namespace: "default", Name: "q",
	})
	require.NoError(t, err)

	obj, ok := res.Object.(*unstructured.Unstructured)
	require.True(t, ok)

	used, _, err := unstructured.NestedStringMap(obj.Object, "status", "used")
	require.NoError(t, err)
	assert.Equal(t, "300m", used["requests.cpu"])
	assert.Equal(t, "2Gi", used["requests.storage"])
}

func TestResourceQuota_PVCNilToClassAssignment(t *testing.T) {
	f := newDelFixture(t)
	ctx := t.Context()
	pvcs := f.cs.CoreV1().PersistentVolumeClaims("default")
	quotas := f.cs.CoreV1().ResourceQuotas("default")
	scStorageKey := corev1.ResourceName("fast.storageclass.storage.k8s.io/requests.storage")
	scCountKey := corev1.ResourceName("fast.storageclass.storage.k8s.io/persistentvolumeclaims")

	_, err := quotas.Create(ctx, newQuota(corev1.ResourceList{
		"requests.storage": resource.MustParse("10Gi"),
		scStorageKey:       resource.MustParse("4Gi"),
		scCountKey:         resource.MustParse("1"),
	}), metav1.CreateOptions{})
	require.NoError(t, err)

	// Omitted spec.storageClassName (nil) can be assigned once to "fast" when within quota.
	nilPVC := newPVC("omitted", "", "3Gi")
	nilPVC.Spec.StorageClassName = nil
	created, err := pvcs.Create(ctx, nilPVC, metav1.CreateOptions{})
	require.NoError(t, err)

	fast := "fast"
	created.Spec.StorageClassName = &fast
	_, err = pvcs.Update(ctx, created, metav1.UpdateOptions{})
	require.NoError(t, err)

	q, err := quotas.Get(ctx, "q", metav1.GetOptions{})
	require.NoError(t, err)
	usedSC := q.Status.Used[scStorageKey]
	usedCount := q.Status.Used[scCountKey]
	assert.Equal(t, "3Gi", usedSC.String())
	assert.Equal(t, "1", usedCount.String())

	// A second omitted-class PVC cannot transition into "fast" because count quota is full.
	nilPVC2 := newPVC("omitted-count", "", "1Gi")
	nilPVC2.Spec.StorageClassName = nil
	created2, err := pvcs.Create(ctx, nilPVC2, metav1.CreateOptions{})
	require.NoError(t, err)

	created2.Spec.StorageClassName = &fast
	_, err = pvcs.Update(ctx, created2, metav1.UpdateOptions{})
	require.True(t, apierrors.IsForbidden(err))
	assert.Contains(t, err.Error(), "fast.storageclass.storage.k8s.io/persistentvolumeclaims")

	still2, err := pvcs.Get(ctx, "omitted-count", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Nil(t, still2.Spec.StorageClassName)

	// Destination class storage limit also refuses nil-to-class assignment when full size exceeds remaining quota.
	require.NoError(t, pvcs.Delete(ctx, "omitted", metav1.DeleteOptions{}))

	nilTooBig := newPVC("omitted-big", "", "5Gi")
	nilTooBig.Spec.StorageClassName = nil
	createdBig, err := pvcs.Create(ctx, nilTooBig, metav1.CreateOptions{})
	require.NoError(t, err)

	createdBig.Spec.StorageClassName = &fast
	_, err = pvcs.Update(ctx, createdBig, metav1.UpdateOptions{})
	require.True(t, apierrors.IsForbidden(err))
	assert.Contains(t, err.Error(), "fast.storageclass.storage.k8s.io/requests.storage")

	q, err = quotas.Get(ctx, "q", metav1.GetOptions{})
	require.NoError(t, err)
	usedSC = q.Status.Used[scStorageKey]
	assert.Equal(t, "0", usedSC.String())

	// Explicit empty storageClassName "" -> "fast" remains rejected as immutable (422 Invalid).
	empty := ""
	explicitEmpty := newPVC("explicit-empty", "", "1Gi")
	explicitEmpty.Spec.StorageClassName = &empty
	createdEmpty, err := pvcs.Create(ctx, explicitEmpty, metav1.CreateOptions{})
	require.NoError(t, err)

	createdEmpty.Spec.StorageClassName = &fast
	_, err = pvcs.Update(ctx, createdEmpty, metav1.UpdateOptions{})
	require.True(t, apierrors.IsInvalid(err))
	assert.Contains(t, err.Error(), "storage class is immutable")

	// Explicit empty storageClassName "" -> null -> "fast" cannot clear immutability via PATCH.
	_, err = pvcs.Patch(ctx, "explicit-empty", types.MergePatchType,
		[]byte(`{"spec":{"storageClassName":null}}`), metav1.PatchOptions{})
	require.True(t, apierrors.IsInvalid(err))
	assert.Contains(t, err.Error(), "storage class is immutable")

	stillEmpty, err := pvcs.Get(ctx, "explicit-empty", metav1.GetOptions{})
	require.NoError(t, err)
	require.NotNil(t, stillEmpty.Spec.StorageClassName)
	assert.Empty(t, *stillEmpty.Spec.StorageClassName)

	_, err = pvcs.Patch(ctx, "explicit-empty", types.MergePatchType,
		[]byte(`{"spec":{"storageClassName":"fast"}}`), metav1.PatchOptions{})
	require.True(t, apierrors.IsInvalid(err))
	assert.Contains(t, err.Error(), "storage class is immutable")

	// Removing an empty beta storage-class annotation when spec.storageClassName is unset succeeds.
	betaEmpty := newPVC("beta-empty", "", "1Gi")
	betaEmpty.Spec.StorageClassName = nil
	betaEmpty.Annotations = map[string]string{corev1.BetaStorageClassAnnotation: ""}
	createdBeta, err := pvcs.Create(ctx, betaEmpty, metav1.CreateOptions{})
	require.NoError(t, err)

	delete(createdBeta.Annotations, corev1.BetaStorageClassAnnotation)
	updatedBeta, err := pvcs.Update(ctx, createdBeta, metav1.UpdateOptions{})
	require.NoError(t, err)
	_, stillAnnotated := updatedBeta.Annotations[corev1.BetaStorageClassAnnotation]
	assert.False(t, stillAnnotated)
	assert.Nil(t, updatedBeta.Spec.StorageClassName)
}

func TestResourceQuota_PVCBetaAnnotationTransitions(t *testing.T) {
	f := newDelFixture(t)
	ctx := t.Context()
	pvcs := f.cs.CoreV1().PersistentVolumeClaims("default")
	quotas := f.cs.CoreV1().ResourceQuotas("default")
	scStorageKey := corev1.ResourceName("fast.storageclass.storage.k8s.io/requests.storage")
	scCountKey := corev1.ResourceName("fast.storageclass.storage.k8s.io/persistentvolumeclaims")

	_, err := quotas.Create(ctx, newQuota(corev1.ResourceList{
		"requests.storage": resource.MustParse("20Gi"),
		scStorageKey:       resource.MustParse("5Gi"),
		scCountKey:         resource.MustParse("1"),
	}), metav1.CreateOptions{})
	require.NoError(t, err)

	// Migrating beta annotation "fast" (with nil spec.storageClassName) into spec.storageClassName="fast" succeeds.
	migrating := newPVC("migrate-beta", "", "3Gi")
	migrating.Spec.StorageClassName = nil
	migrating.Annotations = map[string]string{corev1.BetaStorageClassAnnotation: "fast"}
	createdMig, err := pvcs.Create(ctx, migrating, metav1.CreateOptions{})
	require.NoError(t, err)

	fast := "fast"
	delete(createdMig.Annotations, corev1.BetaStorageClassAnnotation)
	createdMig.Spec.StorageClassName = &fast
	migrated, err := pvcs.Update(ctx, createdMig, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.NotNil(t, migrated.Spec.StorageClassName)
	assert.Equal(t, "fast", *migrated.Spec.StorageClassName)

	q, err := quotas.Get(ctx, "q", metav1.GetOptions{})
	require.NoError(t, err)
	usedSC := q.Status.Used[scStorageKey]
	usedCnt := q.Status.Used[scCountKey]
	assert.Equal(t, "3Gi", usedSC.String())
	assert.Equal(t, "1", usedCnt.String())

	// Changing effective class after migration still returns 422 Invalid.
	slow := "slow"
	migrated.Spec.StorageClassName = &slow
	_, err = pvcs.Update(ctx, migrated, metav1.UpdateOptions{})
	require.True(t, apierrors.IsInvalid(err))
	assert.Contains(t, err.Error(), "storage class is immutable")

	// Empty beta annotation masking spec.storageClassName="fast" cannot bypass destination count quota when removed.
	masked := newPVC("masked-fast", "fast", "3Gi")
	masked.Annotations = map[string]string{corev1.BetaStorageClassAnnotation: ""}
	createdMasked, err := pvcs.Create(ctx, masked, metav1.CreateOptions{})
	require.NoError(t, err)

	delete(createdMasked.Annotations, corev1.BetaStorageClassAnnotation)
	_, err = pvcs.Update(ctx, createdMasked, metav1.UpdateOptions{})
	require.True(t, apierrors.IsForbidden(err))
	assert.Contains(t, err.Error(), "fast.storageclass.storage.k8s.io/persistentvolumeclaims")

	// Raising count quota to 2 still enforces fast storage quota (3Gi + 3Gi > 5Gi) when removing the masking annotation.
	q, err = quotas.Get(ctx, "q", metav1.GetOptions{})
	require.NoError(t, err)
	q.Spec.Hard[scCountKey] = resource.MustParse("2")
	_, err = quotas.Update(ctx, q, metav1.UpdateOptions{})
	require.NoError(t, err)

	_, err = pvcs.Update(ctx, createdMasked, metav1.UpdateOptions{})
	require.True(t, apierrors.IsForbidden(err))
	assert.Contains(t, err.Error(), "fast.storageclass.storage.k8s.io/requests.storage")

	// Removing beta annotation when both spec.storageClassName and annotation are "fast" returns 422 Invalid.
	bothFast := newPVC("both-fast", "fast", "1Gi")
	bothFast.Annotations = map[string]string{corev1.BetaStorageClassAnnotation: "fast"}
	createdBoth, err := pvcs.Create(ctx, bothFast, metav1.CreateOptions{})
	require.NoError(t, err)

	delete(createdBoth.Annotations, corev1.BetaStorageClassAnnotation)
	_, err = pvcs.Update(ctx, createdBoth, metav1.UpdateOptions{})
	require.True(t, apierrors.IsInvalid(err))
	assert.Contains(t, err.Error(), "storage class is immutable")
}

func TestResourceQuota_LimitRangeInitAndLimitDefaulting(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	quotas := f.cs.CoreV1().ResourceQuotas("default")
	pods := f.cs.CoreV1().Pods("default")

	_, err := f.cs.CoreV1().LimitRanges("default").Create(ctx, &corev1.LimitRange{
		ObjectMeta: metav1.ObjectMeta{Name: "lr"},
		Spec: corev1.LimitRangeSpec{Limits: []corev1.LimitRangeItem{{
			Type:           corev1.LimitTypeContainer,
			DefaultRequest: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m")},
			Default:        corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("500m")},
			Max:            corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("4")},
		}}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	_, err = quotas.Create(ctx, newQuota(corev1.ResourceList{
		"requests.cpu": resource.MustParse("1"),
	}), metav1.CreateOptions{})
	require.NoError(t, err)

	// Init container without resources receives LimitRange defaultRequest and satisfies quota.
	initPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "init-defaulted"},
		Spec: corev1.PodSpec{
			InitContainers: []corev1.Container{{Name: "init", Image: "busybox"}},
			Containers:     []corev1.Container{{Name: "app", Image: "nginx"}},
		},
	}

	created, err := pods.Create(ctx, initPod, metav1.CreateOptions{})
	require.NoError(t, err)

	initReq := created.Spec.InitContainers[0].Resources.Requests[corev1.ResourceCPU]
	appReq := created.Spec.Containers[0].Resources.Requests[corev1.ResourceCPU]
	appLim := created.Spec.Containers[0].Resources.Limits[corev1.ResourceCPU]
	assert.Equal(t, "100m", initReq.String())
	// LimitRange default limit (500m) must not be copied over defaultRequest (100m).
	assert.Equal(t, "100m", appReq.String())
	assert.Equal(t, "500m", appLim.String())

	q, err := quotas.Get(ctx, "q", metav1.GetOptions{})
	require.NoError(t, err)
	usedCPU := q.Status.Used[corev1.ResourceName("requests.cpu")]
	assert.Equal(t, "100m", usedCPU.String())

	// Init container violating LimitRange max is rejected with 403.
	tooBigInit := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "init-too-big"},
		Spec: corev1.PodSpec{
			InitContainers: []corev1.Container{{
				Name: "init", Image: "busybox",
				Resources: corev1.ResourceRequirements{
					Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("5")},
				},
			}},
			Containers: []corev1.Container{{Name: "app", Image: "nginx"}},
		},
	}

	_, err = pods.Create(ctx, tooBigInit, metav1.CreateOptions{})
	require.True(t, apierrors.IsForbidden(err))
	assert.Contains(t, err.Error(), "limitrange")

	// App container with only limits.cpu=2 copies limit to request before LimitRange defaultRequest runs.
	limitOnlyApp := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "limit-only-app"},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{
				Name: "app", Image: "nginx",
				Resources: corev1.ResourceRequirements{
					Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")},
				},
			}},
		},
	}

	_, err = pods.Create(ctx, limitOnlyApp, metav1.CreateOptions{})
	require.True(t, apierrors.IsForbidden(err))
	assert.Contains(t, err.Error(), `pods "limit-only-app" is forbidden: exceeded quota: q, requested: requests.cpu=2`)

	// Init container with only limits.cpu=2 also copies limit to request before LimitRange defaultRequest runs.
	limitOnlyInit := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "limit-only-init"},
		Spec: corev1.PodSpec{
			InitContainers: []corev1.Container{{
				Name: "init", Image: "busybox",
				Resources: corev1.ResourceRequirements{
					Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")},
				},
			}},
			Containers: []corev1.Container{{
				Name: "app", Image: "nginx",
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m")},
				},
			}},
		},
	}

	_, err = pods.Create(ctx, limitOnlyInit, metav1.CreateOptions{})
	require.True(t, apierrors.IsForbidden(err))
	assert.Contains(t, err.Error(), `pods "limit-only-init" is forbidden: exceeded quota: q, requested: requests.cpu=2`)
}

func TestResourceQuota_ControllerPodSyncUpdatesUsed(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	quotas := f.cs.CoreV1().ResourceQuotas("default")
	deploys := f.cs.AppsV1().Deployments("default")

	_, err := quotas.Create(ctx, newQuota(corev1.ResourceList{
		"pods":         resource.MustParse("10"),
		"requests.cpu": resource.MustParse("5"),
	}), metav1.CreateOptions{})
	require.NoError(t, err)

	replicas := int32(2)
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web"},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "web"}},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{
						Name: "app", Image: "nginx",
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("250m")},
						},
					}},
				},
			},
		},
	}

	created, err := deploys.Create(ctx, dep, metav1.CreateOptions{})
	require.NoError(t, err)

	q, err := quotas.Get(ctx, "q", metav1.GetOptions{})
	require.NoError(t, err)
	usedPods := q.Status.Used[corev1.ResourcePods]
	usedCPU := q.Status.Used[corev1.ResourceName("requests.cpu")]
	assert.Equal(t, "2", usedPods.String())
	assert.Equal(t, "500m", usedCPU.String())

	one := int32(1)
	created.Spec.Replicas = &one
	_, err = deploys.Update(ctx, created, metav1.UpdateOptions{})
	require.NoError(t, err)

	q, err = quotas.Get(ctx, "q", metav1.GetOptions{})
	require.NoError(t, err)
	usedPods = q.Status.Used[corev1.ResourcePods]
	usedCPU = q.Status.Used[corev1.ResourceName("requests.cpu")]
	assert.Equal(t, "1", usedPods.String())
	assert.Equal(t, "250m", usedCPU.String())
}
