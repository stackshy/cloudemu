package kubernetes_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/stackshy/cloudemu/v2/config"
	k8sapi "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
)

type delFixture struct {
	cs    *kubernetes.Clientset
	base  string
	clock *config.FakeClock
	api   *k8sapi.APIServer
}

func newDelFixture(t *testing.T) delFixture {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	api := k8sapi.NewAPIServer()
	api.SetClock(clock)

	uid, _ := api.RegisterCluster()
	ts := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(ts.Close)

	base := ts.URL + "/k8s/" + uid
	cs, err := kubernetes.NewForConfig(&rest.Config{Host: base, QPS: 1000, Burst: 1000})
	require.NoError(t, err)

	return delFixture{cs: cs, base: base, clock: clock, api: api}
}

func (f delFixture) deployment(t *testing.T, name string, finalizers ...string) *appsv1.Deployment {
	t.Helper()

	replicas := int32(2)
	labels := map[string]string{"app": name}
	dep, err := f.cs.AppsV1().Deployments("default").Create(context.Background(), &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Finalizers: finalizers},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "nginx"}}},
			},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	return dep
}

func (f delFixture) pods(t *testing.T) []corev1.Pod {
	t.Helper()

	list, err := f.cs.CoreV1().Pods("default").List(context.Background(), metav1.ListOptions{})
	require.NoError(t, err)

	return list.Items
}

func (f delFixture) replicaSets(t *testing.T) []appsv1.ReplicaSet {
	t.Helper()

	list, err := f.cs.AppsV1().ReplicaSets("default").List(context.Background(), metav1.ListOptions{})
	require.NoError(t, err)

	return list.Items
}

func propagate(p metav1.DeletionPropagation) metav1.DeleteOptions {
	return metav1.DeleteOptions{PropagationPolicy: &p}
}

func rawStatus(t *testing.T, method, url, contentType, body string) (int, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, url, strings.NewReader(body))
	require.NoError(t, err)

	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)

	defer resp.Body.Close()

	out, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	return resp.StatusCode, string(out)
}

func TestDryRunOtherThanAllIsInvalid(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	f.deployment(t, "web")

	_, err := f.cs.CoreV1().ConfigMaps("default").Create(ctx,
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "cm"}}, metav1.CreateOptions{})
	require.NoError(t, err)

	cms := f.base + "/api/v1/namespaces/default/configmaps"
	deploy := f.base + "/apis/apps/v1/namespaces/default/deployments/web"
	cases := []struct {
		name, method, url, contentType, body, kind string
	}{
		{"delete query", http.MethodDelete, cms + "/cm?dryRun=true", "", "", "DeleteOptions"},
		{"delete body", http.MethodDelete, cms + "/cm", "application/json", `{"dryRun":["Some"]}`, "DeleteOptions"},
		{"deletecollection", http.MethodDelete, cms + "?dryRun=true", "", "", "DeleteOptions"},
		{"create", http.MethodPost, cms + "?dryRun=true", "application/json", `{"metadata":{"name":"x"}}`, "CreateOptions"},
		{"update", http.MethodPut, cms + "/cm?dryRun=1", "application/json", `{"metadata":{"name":"cm"}}`, "UpdateOptions"},
		{"patch", http.MethodPatch, cms + "/cm?dryRun=", "application/merge-patch+json", `{}`, "PatchOptions"},
		{"scale", http.MethodPatch, deploy + "/scale?dryRun=true", "application/merge-patch+json",
			`{"spec":{"replicas":5}}`, "PatchOptions"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, body := rawStatus(t, tc.method, tc.url, tc.contentType, tc.body)
			assert.Equal(t, http.StatusUnprocessableEntity, code, body)
			assert.Contains(t, body, tc.kind+`.meta.k8s.io \"\" is invalid: dryRun: Unsupported value`)
		})
	}

	list, err := f.cs.CoreV1().ConfigMaps("default").List(ctx, metav1.ListOptions{FieldSelector: "metadata.name=cm"})
	require.NoError(t, err)
	assert.Len(t, list.Items, 1)

	code, body := rawStatus(t, http.MethodDelete, cms+"/cm", "application/json", `{"propagationPolicy":"Sideways"}`)
	assert.Equal(t, http.StatusUnprocessableEntity, code, body)
}

func TestDryRunSubresourceWritesNothing(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	f.deployment(t, "web")

	all := metav1.PatchOptions{DryRun: []string{metav1.DryRunAll}}
	patch := []byte(`{"spec":{"replicas":5}}`)

	_, err := f.cs.AppsV1().Deployments("default").Patch(ctx, "web", types.MergePatchType, patch, all, "scale")
	require.NoError(t, err)

	rs := f.replicaSets(t)[0]
	_, err = f.cs.AppsV1().ReplicaSets("default").Patch(ctx, rs.Name, types.MergePatchType, patch, all, "scale")
	require.NoError(t, err)

	assert.Len(t, f.pods(t), 2)
	assert.Equal(t, int32(2), *f.replicaSets(t)[0].Spec.Replicas)
}

func TestEvictionAdvertisedAndStatus(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()

	res, err := f.cs.Discovery().ServerResourcesForGroupVersion("v1")
	require.NoError(t, err)

	var found bool

	for _, r := range res.APIResources {
		if r.Name == "pods/eviction" {
			found = true

			assert.Equal(t, "Eviction", r.Kind)
			assert.Equal(t, "policy", r.Group)
			assert.Equal(t, "v1", r.Version)
			assert.Equal(t, metav1.Verbs{"create"}, r.Verbs)
		}
	}

	require.True(t, found, "pods/eviction not advertised")

	f.deployment(t, "web")

	budget := intstr.FromInt32(2)
	_, err = f.cs.PolicyV1().PodDisruptionBudgets("default").Create(ctx, &policyv1.PodDisruptionBudget{
		ObjectMeta: metav1.ObjectMeta{Name: "web"},
		Spec: policyv1.PodDisruptionBudgetSpec{
			MinAvailable: &budget, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	name := f.pods(t)[0].Name
	eviction := &policyv1.Eviction{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}}

	err = f.cs.PolicyV1().Evictions("default").Evict(ctx, eviction)
	require.True(t, apierrors.IsTooManyRequests(err), "got %v", err)
	assert.Equal(t, "Cannot evict pod as it would violate the pod's disruption budget.", err.Error())
	assert.True(t, apierrors.HasStatusCause(err, "DisruptionBudget"))

	code, body := rawStatus(t, http.MethodDelete,
		f.base+"/apis/policy/v1/namespaces/default/poddisruptionbudgets/web", "", "")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, `"kind":"Status"`)

	code, body = rawStatus(t, http.MethodPost, f.base+"/api/v1/namespaces/default/pods/"+name+"/eviction",
		"application/json", `{"apiVersion":"policy/v1","kind":"Eviction","metadata":{"name":"`+name+`"}}`)
	assert.Equal(t, http.StatusCreated, code, body)

	// The ReplicaSet replaces the evicted Pod.
	after := f.pods(t)
	require.Len(t, after, 2)
	assert.NotContains(t, []string{after[0].Name, after[1].Name}, name)
}

func TestEvictionKeepsFinalizedPodAndRejectsTwoBudgets(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()

	_, err := f.cs.CoreV1().Pods("default").Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Labels: map[string]string{"a": "b"}, Finalizers: []string{"x.io/f"}},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "nginx"}}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	eviction := &policyv1.Eviction{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "default"}}
	require.NoError(t, f.cs.PolicyV1().Evictions("default").Evict(ctx, eviction))

	pod, err := f.cs.CoreV1().Pods("default").Get(ctx, "p", metav1.GetOptions{})
	require.NoError(t, err)
	assert.NotNil(t, pod.DeletionTimestamp)

	for _, name := range []string{"one", "two"} {
		zero := intstr.FromInt32(0)
		_, err = f.cs.PolicyV1().PodDisruptionBudgets("default").Create(ctx, &policyv1.PodDisruptionBudget{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: policyv1.PodDisruptionBudgetSpec{
				MinAvailable: &zero, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"a": "c"}},
			},
		}, metav1.CreateOptions{})
		require.NoError(t, err)
	}

	_, err = f.cs.CoreV1().Pods("default").Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "q", Labels: map[string]string{"a": "c"}},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "nginx"}}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	err = f.cs.PolicyV1().Evictions("default").Evict(ctx,
		&policyv1.Eviction{ObjectMeta: metav1.ObjectMeta{Name: "q", Namespace: "default"}})
	require.True(t, apierrors.IsInternalError(err), "got %v", err)
}

func TestOrphanPropagationKeepsDependents(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	f.deployment(t, "web")

	require.NoError(t, f.cs.AppsV1().Deployments("default").Delete(ctx, "web", propagate(metav1.DeletePropagationOrphan)))

	sets := f.replicaSets(t)
	require.Len(t, sets, 1)
	assert.Empty(t, sets[0].OwnerReferences)
	assert.Len(t, f.pods(t), 2)

	require.NoError(t, f.cs.AppsV1().ReplicaSets("default").Delete(ctx, sets[0].Name,
		propagate(metav1.DeletePropagationOrphan)))
	assert.Empty(t, f.replicaSets(t))

	pods := f.pods(t)
	require.Len(t, pods, 2)
	assert.Empty(t, pods[0].OwnerReferences)
}

func TestForegroundDeletesDependentsFirst(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	f.deployment(t, "web")

	// A finalizer on one Pod holds the whole chain.
	held := f.pods(t)[0].Name
	_, err := f.cs.CoreV1().Pods("default").Patch(ctx, held, types.MergePatchType,
		[]byte(`{"metadata":{"finalizers":["x.io/hold"]}}`), metav1.PatchOptions{})
	require.NoError(t, err)

	require.NoError(t, f.cs.AppsV1().Deployments("default").Delete(ctx, "web",
		propagate(metav1.DeletePropagationForeground)))

	dep, err := f.cs.AppsV1().Deployments("default").Get(ctx, "web", metav1.GetOptions{})
	require.NoError(t, err)
	assert.NotNil(t, dep.DeletionTimestamp)
	assert.Contains(t, dep.Finalizers, metav1.FinalizerDeleteDependents)

	sets := f.replicaSets(t)
	require.Len(t, sets, 1)
	assert.Contains(t, sets[0].Finalizers, metav1.FinalizerDeleteDependents)
	require.Len(t, f.pods(t), 1, "no replacement pods while terminating")

	_, err = f.cs.CoreV1().Pods("default").Patch(ctx, held, types.MergePatchType,
		[]byte(`{"metadata":{"finalizers":null}}`), metav1.PatchOptions{})
	require.NoError(t, err)

	_, err = f.cs.AppsV1().Deployments("default").Get(ctx, "web", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err), "got %v", err)
	assert.Empty(t, f.replicaSets(t))
	assert.Empty(t, f.pods(t))
}

func TestForegroundEventOrder(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	f.deployment(t, "web")

	w, err := f.cs.AppsV1().Deployments("default").Watch(ctx, metav1.ListOptions{ResourceVersion: "0"})
	require.NoError(t, err)

	defer w.Stop()

	require.NoError(t, f.cs.AppsV1().Deployments("default").Delete(ctx, "web",
		propagate(metav1.DeletePropagationForeground)))

	var terminating bool

	timeout := time.After(5 * time.Second)

	for {
		select {
		case ev := <-w.ResultChan():
			dep, ok := ev.Object.(*appsv1.Deployment)
			require.True(t, ok)

			terminating = terminating || dep.DeletionTimestamp != nil

			if ev.Type == "DELETED" {
				assert.True(t, terminating, "DELETED before the terminating MODIFIED")
				assert.Empty(t, f.pods(t))

				return
			}
		case <-timeout:
			t.Fatal("no DELETED event")
		}
	}
}

func TestJobDeleteOrphansByDefault(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()

	_, err := f.cs.BatchV1().Jobs("default").Create(ctx, &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j"},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyNever, Containers: []corev1.Container{{Name: "c", Image: "busybox"}},
		}}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	before := len(f.pods(t))
	require.Positive(t, before)
	require.NoError(t, f.cs.BatchV1().Jobs("default").Delete(ctx, "j", metav1.DeleteOptions{}))
	assert.Len(t, f.pods(t), before)
}

func TestPodGracePeriod(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	pods := f.cs.CoreV1().Pods("default")

	create := func(name string, finalizers ...string) {
		_, err := pods.Create(ctx, &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Finalizers: finalizers},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "nginx"}}},
		}, metav1.CreateOptions{})
		require.NoError(t, err)
	}
	get := func(name string) *corev1.Pod {
		pod, err := pods.Get(ctx, name, metav1.GetOptions{})
		require.NoError(t, err)

		return pod
	}
	grace := func(n int64) metav1.DeleteOptions { return metav1.DeleteOptions{GracePeriodSeconds: &n} }

	create("p")
	require.NoError(t, pods.Delete(ctx, "p", grace(30)))

	pod := get("p")
	require.NotNil(t, pod.DeletionTimestamp)
	assert.Equal(t, int64(30), *pod.DeletionGracePeriodSeconds)
	assert.True(t, pod.DeletionTimestamp.Time.Equal(f.clock.Now().Add(30*time.Second)))

	// A longer or unstated grace changes nothing; a shorter one applies.
	require.NoError(t, pods.Delete(ctx, "p", grace(60)))
	require.NoError(t, pods.Delete(ctx, "p", metav1.DeleteOptions{}))
	require.NoError(t, pods.Delete(ctx, "p", grace(5)))
	assert.Equal(t, int64(5), *get("p").DeletionGracePeriodSeconds)

	f.clock.Advance(4 * time.Second)
	get("p")
	f.clock.Advance(time.Second)
	assert.True(t, f.api.TickAll(context.Background()))

	_, err := pods.Get(ctx, "p", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err))

	create("forced")
	require.NoError(t, pods.Delete(ctx, "forced", grace(30)))
	require.NoError(t, pods.Delete(ctx, "forced", grace(0)))
	_, err = pods.Get(ctx, "forced", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err))

	create("held", "x.io/f")
	require.NoError(t, pods.Delete(ctx, "held", grace(5)))
	_, err = pods.Patch(ctx, "held", types.MergePatchType, []byte(`{"metadata":{"finalizers":null}}`), metav1.PatchOptions{})
	require.NoError(t, err)
	assert.NotNil(t, get("held").DeletionTimestamp, "grace still running")

	f.clock.Advance(5 * time.Second)
	_, err = pods.Get(ctx, "held", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err))
}

func TestYAMLAndQueryDeleteOptions(t *testing.T) {
	f := newDelFixture(t)
	f.deployment(t, "web")
	url := f.base + "/apis/apps/v1/namespaces/default/deployments/web"

	code, body := rawStatus(t, http.MethodDelete, url, "application/yaml",
		"apiVersion: v1\nkind: DeleteOptions\ndryRun:\n- All\n")
	require.Equal(t, http.StatusOK, code, body)
	assert.Len(t, f.replicaSets(t), 1)

	code, body = rawStatus(t, http.MethodDelete, url+"?propagationPolicy=Orphan", "", "")
	require.Equal(t, http.StatusOK, code, body)
	assert.Len(t, f.replicaSets(t), 1)
	assert.Len(t, f.pods(t), 2)

	code, _ = rawStatus(t, http.MethodDelete, url+"x", "application/yaml", ":\n:")
	assert.Equal(t, http.StatusBadRequest, code)
}

func TestFinalizersOnServiceAccountAndPDB(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	accounts := f.cs.CoreV1().ServiceAccounts("default")
	budgets := f.cs.PolicyV1().PodDisruptionBudgets("default")
	meta := metav1.ObjectMeta{Name: "a", Finalizers: []string{"x.io/f"}}

	_, err := accounts.Create(ctx, &corev1.ServiceAccount{ObjectMeta: meta}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = budgets.Create(ctx, &policyv1.PodDisruptionBudget{ObjectMeta: meta}, metav1.CreateOptions{})
	require.NoError(t, err)

	require.NoError(t, accounts.Delete(ctx, "a", metav1.DeleteOptions{}))
	require.NoError(t, budgets.Delete(ctx, "a", metav1.DeleteOptions{}))

	sa, err := accounts.Get(ctx, "a", metav1.GetOptions{})
	require.NoError(t, err)
	require.NotNil(t, sa.DeletionTimestamp)

	pdb, err := budgets.Get(ctx, "a", metav1.GetOptions{})
	require.NoError(t, err)
	require.NotNil(t, pdb.DeletionTimestamp)

	sa.Finalizers, pdb.Finalizers = nil, nil
	_, err = accounts.Update(ctx, sa, metav1.UpdateOptions{})
	require.NoError(t, err)
	_, err = budgets.Update(ctx, pdb, metav1.UpdateOptions{})
	require.NoError(t, err)

	_, err = accounts.Get(ctx, "a", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err))
	_, err = budgets.Get(ctx, "a", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err))
}
