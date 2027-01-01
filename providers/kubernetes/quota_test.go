package kubernetes_test

import (
	"net/http"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
		"configmaps":             resource.MustParse("10"),
		"pods":                   resource.MustParse("5"),
		"count/pods":             resource.MustParse("6"),
		"count/deployments.apps": resource.MustParse("2"),
		"requests.cpu":           resource.MustParse("4"),
	}))

	wantQuotaStatus(t, base,
		map[corev1.ResourceName]string{
			"configmaps": "10", "pods": "5", "count/pods": "6", "count/deployments.apps": "2", "requests.cpu": "4",
		},
		map[corev1.ResourceName]string{
			"configmaps": "1", "pods": "1", "count/pods": "2", "count/deployments.apps": "0",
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
