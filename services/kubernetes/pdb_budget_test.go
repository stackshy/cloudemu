package kubernetes_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func (f delFixture) cordon(t *testing.T, on bool) {
	t.Helper()

	patch := []byte(`{"spec":{"unschedulable":false}}`)
	if on {
		patch = []byte(`{"spec":{"unschedulable":true}}`)
	}

	nodes, err := f.cs.CoreV1().Nodes().List(context.Background(), metav1.ListOptions{})
	require.NoError(t, err)

	_, err = f.cs.CoreV1().Nodes().Patch(context.Background(), nodes.Items[0].Name, types.MergePatchType,
		patch, metav1.PatchOptions{})
	require.NoError(t, err)
}

func (f delFixture) budget(t *testing.T, spec policyv1.PodDisruptionBudgetSpec, app string) {
	t.Helper()

	spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{"app": app}}
	_, err := f.cs.PolicyV1().PodDisruptionBudgets("default").Create(context.Background(),
		&policyv1.PodDisruptionBudget{ObjectMeta: metav1.ObjectMeta{Name: app}, Spec: spec}, metav1.CreateOptions{})
	require.NoError(t, err)
}

func (f delFixture) status(t *testing.T, name string) policyv1.PodDisruptionBudgetStatus {
	t.Helper()

	pdb, err := f.cs.PolicyV1().PodDisruptionBudgets("default").Get(context.Background(), name, metav1.GetOptions{})
	require.NoError(t, err)

	return pdb.Status
}

// drain tries to evict every Running Pod once and returns how many went.
func (f delFixture) drain(t *testing.T) int {
	t.Helper()

	evicted := 0

	for _, pod := range f.pods(t) {
		if pod.Status.Phase != corev1.PodRunning {
			continue
		}

		err := f.cs.PolicyV1().Evictions("default").Evict(context.Background(),
			&policyv1.Eviction{ObjectMeta: metav1.ObjectMeta{Name: pod.Name, Namespace: "default"}})
		if err == nil {
			evicted++

			continue
		}

		require.True(t, apierrors.IsTooManyRequests(err), "got %v", err)
	}

	return evicted
}

func TestPDBUsesControllerScale(t *testing.T) {
	one, half := intstr.FromInt32(1), intstr.FromString("50%")
	quarter := intstr.FromString("25%")

	cases := []struct {
		name            string
		replicas        int32
		spec            policyv1.PodDisruptionBudgetSpec
		evicted         int
		desired, expect int32
	}{
		{"maxUnavailable int of 3", 3, policyv1.PodDisruptionBudgetSpec{MaxUnavailable: &one}, 1, 2, 3},
		{"maxUnavailable int of 4", 4, policyv1.PodDisruptionBudgetSpec{MaxUnavailable: &one}, 1, 3, 4},
		{"maxUnavailable percent rounds up", 3, policyv1.PodDisruptionBudgetSpec{MaxUnavailable: &quarter}, 1, 2, 3},
		{"maxUnavailable half of 3", 3, policyv1.PodDisruptionBudgetSpec{MaxUnavailable: &half}, 2, 1, 3},
		{"minAvailable percent of 4", 4, policyv1.PodDisruptionBudgetSpec{MinAvailable: &half}, 2, 2, 4},
		{"minAvailable percent of 3", 3, policyv1.PodDisruptionBudgetSpec{MinAvailable: &half}, 1, 2, 3},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newDelFixture(t)
			ctx := context.Background()
			f.deployment(t, "web")

			_, err := f.cs.AppsV1().Deployments("default").Patch(ctx, "web", types.MergePatchType,
				[]byte(`{"spec":{"replicas":`+strconv.Itoa(int(tc.replicas))+`}}`), metav1.PatchOptions{})
			require.NoError(t, err)

			f.budget(t, tc.spec, "web")
			f.cordon(t, true)

			assert.Equal(t, tc.evicted, f.drain(t))
			assert.Zero(t, f.drain(t), "replacements are Pending on the cordoned node")

			got := f.status(t, "web")
			assert.Equal(t, tc.expect, got.ExpectedPods)
			assert.Equal(t, tc.desired, got.DesiredHealthy)
			assert.Equal(t, tc.desired, got.CurrentHealthy)
			assert.Zero(t, got.DisruptionsAllowed)
			assert.Len(t, f.pods(t), int(tc.replicas))

			f.cordon(t, false)

			dep, err := f.cs.AppsV1().Deployments("default").Get(ctx, "web", metav1.GetOptions{})
			require.NoError(t, err)
			assert.Equal(t, tc.replicas, dep.Status.ReadyReplicas)
			assert.Equal(t, tc.replicas, f.status(t, "web").CurrentHealthy)
		})
	}
}

func TestTerminatingPodsAreNotReplicas(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	labels := map[string]string{"app": "db"}
	two := int32(2)

	_, err := f.cs.AppsV1().StatefulSets("default").Create(ctx, &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "db"},
		Spec: appsv1.StatefulSetSpec{
			Replicas: &two, Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "nginx"}}},
			},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	grace := int64(10)
	before, err := f.cs.CoreV1().Pods("default").Get(ctx, "db-0", metav1.GetOptions{})
	require.NoError(t, err)
	require.NoError(t, f.cs.CoreV1().Pods("default").Delete(ctx, "db-0",
		metav1.DeleteOptions{GracePeriodSeconds: &grace}))

	sts, err := f.cs.AppsV1().StatefulSets("default").Get(ctx, "db", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, int32(1), sts.Status.ReadyReplicas)

	f.clock.Advance(10 * time.Second)

	after, err := f.cs.CoreV1().Pods("default").Get(ctx, "db-0", metav1.GetOptions{})
	require.NoError(t, err)
	assert.NotEqual(t, before.UID, after.UID)
	assert.Nil(t, after.DeletionTimestamp)

	// A Deployment gets its replacement at once, and a scale-up counts only live Pods.
	f.deployment(t, "web")

	var name string

	for _, p := range f.pods(t) {
		if p.Labels["app"] == "web" {
			name = p.Name
		}
	}

	require.NoError(t, f.cs.CoreV1().Pods("default").Delete(ctx, name, metav1.DeleteOptions{GracePeriodSeconds: &grace}))
	_, err = f.cs.AppsV1().Deployments("default").Patch(ctx, "web", types.MergePatchType,
		[]byte(`{"spec":{"replicas":4}}`), metav1.PatchOptions{})
	require.NoError(t, err)

	live, terminating := 0, 0

	for _, p := range f.pods(t) {
		switch {
		case p.Labels["app"] != "web":
		case p.DeletionTimestamp == nil:
			live++
		default:
			terminating++
		}
	}

	assert.Equal(t, 4, live)
	assert.Equal(t, 1, terminating)
}

func TestForegroundCycleIsReleased(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	sets := f.cs.AppsV1().ReplicaSets("default")
	zero := int32(0)

	create := func(name string) types.UID {
		rs, err := sets.Create(ctx, &appsv1.ReplicaSet{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: appsv1.ReplicaSetSpec{
				Replicas: &zero, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"a": name}},
			},
		}, metav1.CreateOptions{})
		require.NoError(t, err)

		return rs.UID
	}
	own := func(name, owner string, uid types.UID) {
		_, err := sets.Patch(ctx, name, types.MergePatchType, []byte(`{"metadata":{"ownerReferences":[{"apiVersion":"apps/v1",`+
			`"kind":"ReplicaSet","name":"`+owner+`","uid":"`+string(uid)+`","blockOwnerDeletion":true}]}}`), metav1.PatchOptions{})
		require.NoError(t, err)
	}

	self, a, b := create("self"), create("a"), create("b")
	own("self", "self", self)
	own("a", "b", b)
	own("b", "a", a)

	for _, name := range []string{"self", "a"} {
		require.NoError(t, sets.Delete(ctx, name, propagate(metav1.DeletePropagationForeground)))
	}

	assert.Empty(t, f.replicaSets(t))
}

func TestRepeatedEvictionAndNameMismatch(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	pods := f.cs.CoreV1().Pods("default")

	_, err := pods.Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Finalizers: []string{"x.io/f"}},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "nginx"}}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	code, body := rawStatus(t, http.MethodPost, f.base+"/api/v1/namespaces/default/pods/p/eviction",
		"application/json", `{"metadata":{"name":"other"}}`)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, body, "name in URL does not match name in Eviction object")

	eviction := &policyv1.Eviction{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "default"}}
	require.NoError(t, f.cs.PolicyV1().Evictions("default").Evict(ctx, eviction))

	first, err := pods.Get(ctx, "p", metav1.GetOptions{})
	require.NoError(t, err)
	require.NoError(t, f.cs.PolicyV1().Evictions("default").Evict(ctx, eviction))

	second, err := pods.Get(ctx, "p", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, first.ResourceVersion, second.ResourceVersion)

	targets := 0

	for _, c := range second.Status.Conditions {
		if c.Type == corev1.DisruptionTarget {
			targets++
		}
	}

	assert.Equal(t, 1, targets)
}

func TestNoNewFinalizersOnceDeleting(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	cms := f.cs.CoreV1().ConfigMaps("default")
	sets := f.cs.AppsV1().ReplicaSets("default")
	zero := int32(0)
	meta := metav1.ObjectMeta{Name: "x", Finalizers: []string{"x.io/a"}}

	_, err := cms.Create(ctx, &corev1.ConfigMap{ObjectMeta: meta}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = sets.Create(ctx, &appsv1.ReplicaSet{ObjectMeta: meta, Spec: appsv1.ReplicaSetSpec{Replicas: &zero}},
		metav1.CreateOptions{})
	require.NoError(t, err)
	require.NoError(t, cms.Delete(ctx, "x", metav1.DeleteOptions{}))
	require.NoError(t, sets.Delete(ctx, "x", metav1.DeleteOptions{}))

	add := []byte(`{"metadata":{"finalizers":["x.io/a","x.io/b"]}}`)
	_, err = cms.Patch(ctx, "x", types.MergePatchType, add, metav1.PatchOptions{})
	require.True(t, apierrors.IsInvalid(err), "got %v", err)
	assert.Contains(t, err.Error(), "no new finalizers can be added if the object is being deleted")

	_, err = sets.Patch(ctx, "x", types.MergePatchType, add, metav1.PatchOptions{})
	require.True(t, apierrors.IsInvalid(err), "got %v", err)

	cm, err := cms.Get(ctx, "x", metav1.GetOptions{})
	require.NoError(t, err)

	cm.Finalizers = []string{"x.io/b"}
	_, err = cms.Update(ctx, cm, metav1.UpdateOptions{})
	require.True(t, apierrors.IsInvalid(err), "got %v", err)

	_, err = cms.Patch(ctx, "x", types.MergePatchType, []byte(`{"metadata":{"finalizers":null}}`), metav1.PatchOptions{})
	require.NoError(t, err)
}

func TestServerSideApplyOnDeletingObject(t *testing.T) {
	f := newDelFixture(t)

	code, body := rawStatus(t, http.MethodPost, f.base+"/apis/apiextensions.k8s.io/v1/customresourcedefinitions",
		"application/json", `{"apiVersion":"apiextensions.k8s.io/v1","kind":"CustomResourceDefinition",`+
			`"metadata":{"name":"widgets.x.io"},"spec":{"group":"x.io","scope":"Namespaced",`+
			`"names":{"plural":"widgets","kind":"Widget"},"versions":[{"name":"v1","served":true,"storage":true}]}}`)
	require.Equal(t, http.StatusCreated, code, body)

	cases := []struct{ name, collection, apiVersion, kind string }{
		{"typed", "/api/v1/namespaces/default/configmaps", "v1", "ConfigMap"},
		{"registry", "/apis/apps/v1/namespaces/default/replicasets", "apps/v1", "ReplicaSet"},
		{"custom", "/apis/x.io/v1/namespaces/default/widgets", "x.io/v1", "Widget"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			url := f.base + tc.collection + "/o"
			apply := func(query, finalizers string) (int, string) {
				return rawStatus(t, http.MethodPatch, url+"?fieldManager=t&force=true"+query, "application/apply-patch+yaml",
					`{"apiVersion":"`+tc.apiVersion+`","kind":"`+tc.kind+`","metadata":{"name":"o","finalizers":[`+finalizers+`]}}`)
			}

			code, body := apply("", `"x.io/a"`)
			require.Less(t, code, http.StatusMultipleChoices, body)

			// A dry-run apply leaves the stored object alone.
			code, body = apply("&dryRun=All", `"x.io/a","x.io/dry"`)
			require.Equal(t, http.StatusOK, code, body)

			code, body = rawStatus(t, http.MethodDelete, url, "", "")
			require.Equal(t, http.StatusOK, code, body)

			code, body = apply("", `"x.io/a","x.io/b"`)
			assert.Equal(t, http.StatusUnprocessableEntity, code, body)
			assert.Contains(t, body, "no new finalizers can be added")

			code, body = apply("", `"x.io/a"`)
			assert.Equal(t, http.StatusOK, code, body)

			_, body = rawStatus(t, http.MethodGet, url, "", "")
			assert.NotContains(t, body, `"x.io/b"`)
			assert.NotContains(t, body, `"x.io/dry"`)
		})
	}
}
