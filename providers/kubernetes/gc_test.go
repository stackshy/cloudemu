package kubernetes_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	k8sapi "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
)

func (f delFixture) configMap(t *testing.T, name string, finalizers []string, owners ...metav1.OwnerReference) *corev1.ConfigMap {
	t.Helper()

	cm, err := f.cs.CoreV1().ConfigMaps("default").Create(context.Background(), &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: name, Finalizers: finalizers, OwnerReferences: owners},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	return cm
}

func (f delFixture) hasConfigMap(t *testing.T, name string) bool {
	t.Helper()

	_, err := f.cs.CoreV1().ConfigMaps("default").Get(context.Background(), name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return false
	}

	require.NoError(t, err)

	return true
}

func ownerOf(apiVersion, kind string, obj metav1.Object) metav1.OwnerReference {
	block := true

	return metav1.OwnerReference{
		APIVersion: apiVersion, Kind: kind, Name: obj.GetName(), UID: obj.GetUID(), BlockOwnerDeletion: &block,
	}
}

func TestOwnerGC_DependentsOfEveryKind(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	core := f.cs.CoreV1()
	dep := f.deployment(t, "web")
	ref := ownerOf("apps/v1", "Deployment", dep)
	meta := metav1.ObjectMeta{Name: "owned", OwnerReferences: []metav1.OwnerReference{ref}}

	f.configMap(t, "owned", nil, ref)
	// Owned in turn by the dependent, to follow the chain down.
	cm := f.configMap(t, "child", nil, ref)
	f.configMap(t, "grandchild", nil, ownerOf("v1", "ConfigMap", cm))
	f.configMap(t, "held", []string{"example.com/hold"}, ref)

	_, err := core.Secrets("default").Create(ctx, &corev1.Secret{ObjectMeta: meta}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = core.Services("default").Create(ctx, &corev1.Service{
		ObjectMeta: meta, Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 80}}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = core.PersistentVolumeClaims("default").Create(ctx,
		&corev1.PersistentVolumeClaim{ObjectMeta: meta, Spec: testClaimSpec()}, metav1.CreateOptions{})
	require.NoError(t, err)

	require.NoError(t, f.cs.AppsV1().Deployments("default").Delete(ctx, "web", metav1.DeleteOptions{}))

	for _, name := range []string{"owned", "child", "grandchild"} {
		assert.False(t, f.hasConfigMap(t, name), name)
	}

	held, err := core.ConfigMaps("default").Get(ctx, "held", metav1.GetOptions{})
	require.NoError(t, err)
	assert.NotNil(t, held.DeletionTimestamp)

	_, err = core.Secrets("default").Get(ctx, "owned", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err), "secret: %v", err)
	_, err = core.Services("default").Get(ctx, "owned", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err), "service: %v", err)
	_, err = core.PersistentVolumeClaims("default").Get(ctx, "owned", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err), "pvc: %v", err)
}

func TestOwnerGC_DanglingAndSharedOwners(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	first := f.configMap(t, "first", nil)
	second := f.configMap(t, "second", nil)
	f.configMap(t, "shared", nil, ownerOf("v1", "ConfigMap", first), ownerOf("v1", "ConfigMap", second))

	require.NoError(t, f.cs.CoreV1().ConfigMaps("default").Delete(ctx, "first", metav1.DeleteOptions{}))

	shared, err := f.cs.CoreV1().ConfigMaps("default").Get(ctx, "shared", metav1.GetOptions{})
	require.NoError(t, err)
	require.Len(t, shared.OwnerReferences, 1)
	assert.Equal(t, second.UID, shared.OwnerReferences[0].UID)

	// The same name with a new UID is not the owner.
	f.configMap(t, "first", nil)
	f.configMap(t, "stale", nil, ownerOf("v1", "ConfigMap", first))
	assert.False(t, f.hasConfigMap(t, "stale"))

	// A kind the emulator cannot resolve is left alone.
	f.configMap(t, "unknown", nil, ownerOf("example.org/v1", "Gadget", &metav1.ObjectMeta{Name: "g", UID: "1"}))
	assert.True(t, f.hasConfigMap(t, "unknown"))
}

func TestOwnerGC_OrphanAndForeground(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	cms := f.cs.CoreV1().ConfigMaps("default")

	owner := f.configMap(t, "owner", nil)
	f.configMap(t, "kept", nil, ownerOf("v1", "ConfigMap", owner))
	require.NoError(t, cms.Delete(ctx, "owner", propagate(metav1.DeletePropagationOrphan)))

	kept, err := cms.Get(ctx, "kept", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Empty(t, kept.OwnerReferences)

	fg := f.configMap(t, "fg", nil)
	blocker := f.configMap(t, "blocker", []string{"example.com/hold"}, ownerOf("v1", "ConfigMap", fg))
	require.NoError(t, cms.Delete(ctx, "fg", propagate(metav1.DeletePropagationForeground)))
	assert.True(t, f.hasConfigMap(t, "fg"), "the owner waits for its blocking dependent")

	blocker, err = cms.Get(ctx, blocker.Name, metav1.GetOptions{})
	require.NoError(t, err)

	blocker.Finalizers = nil
	_, err = cms.Update(ctx, blocker, metav1.UpdateOptions{})
	require.NoError(t, err)
	assert.False(t, f.hasConfigMap(t, "blocker"))
	assert.False(t, f.hasConfigMap(t, "fg"))
}

// A cluster-scoped object cannot be owned by a namespaced one: upstream cannot
// resolve the reference and keeps the object.
func TestOwnerGC_ClusterScopedWithNamespacedOwner(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	roles := f.cs.RbacV1().ClusterRoles()
	owner := f.configMap(t, "owner", nil)

	for name, ref := range map[string]metav1.OwnerReference{
		"live":     ownerOf("v1", "ConfigMap", owner),
		"dangling": ownerOf("v1", "ConfigMap", &metav1.ObjectMeta{Name: "none", UID: "gone"}),
	} {
		_, err := roles.Create(ctx, &rbacv1.ClusterRole{
			ObjectMeta: metav1.ObjectMeta{Name: name, OwnerReferences: []metav1.OwnerReference{ref}},
		}, metav1.CreateOptions{})
		require.NoError(t, err)
	}

	require.NoError(t, f.cs.CoreV1().ConfigMaps("default").Delete(ctx, "owner", propagate(metav1.DeletePropagationForeground)))
	assert.False(t, f.hasConfigMap(t, "owner"), "an unresolvable reference holds nothing up")

	for _, name := range []string{"live", "dangling"} {
		role, err := roles.Get(ctx, name, metav1.GetOptions{})
		require.NoError(t, err, name)
		assert.Len(t, role.OwnerReferences, 1, name)
	}
}

func TestOwnerGC_PodDisruptionBudgetAndAddedReference(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	cms := f.cs.CoreV1().ConfigMaps("default")
	pdbs := f.cs.PolicyV1().PodDisruptionBudgets("default")
	owner := f.configMap(t, "owner", nil)

	pdb, err := pdbs.Create(ctx, &policyv1.PodDisruptionBudget{ObjectMeta: metav1.ObjectMeta{
		Name: "p", OwnerReferences: []metav1.OwnerReference{ownerOf("v1", "ConfigMap", owner)},
	}}, metav1.CreateOptions{})
	require.NoError(t, err)
	f.configMap(t, "under-pdb", nil, ownerOf("policy/v1", "PodDisruptionBudget", pdb))
	// The reference is added after the object exists.
	f.configMap(t, "adopted", nil)
	_, err = cms.Patch(ctx, "adopted", types.MergePatchType, []byte(`{"metadata":{"ownerReferences":[{"apiVersion":"v1",`+
		`"kind":"ConfigMap","name":"owner","uid":"`+string(owner.UID)+`"}]}}`), metav1.PatchOptions{})
	require.NoError(t, err)

	require.NoError(t, cms.Delete(ctx, "owner", metav1.DeleteOptions{}))

	_, err = pdbs.Get(ctx, "p", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err), "pdb: %v", err)
	assert.False(t, f.hasConfigMap(t, "under-pdb"))
	assert.False(t, f.hasConfigMap(t, "adopted"))
}

func TestOwnerGC_AfterRestore(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	owner := f.configMap(t, "owner", nil)
	f.configMap(t, "owned", nil, ownerOf("v1", "ConfigMap", owner))

	data, err := snapshottest.Take(ctx, f.api, snapshot.Options{})
	require.NoError(t, err)

	restored := k8sapi.NewAPIServer()
	require.NoError(t, restored.Restore(ctx, data))

	ts := httptest.NewServer(k8sserver.New(restored))
	t.Cleanup(ts.Close)

	g := newDelFixture(t)
	g.cs, err = kubernetes.NewForConfig(&rest.Config{Host: ts.URL + f.base[strings.Index(f.base, "/k8s/"):]})
	require.NoError(t, err)

	require.NoError(t, g.cs.CoreV1().ConfigMaps("default").Delete(ctx, "owner", metav1.DeleteOptions{}))
	assert.False(t, g.hasConfigMap(t, "owned"))
}

// createConfigMaps times n creates served without the network.
func createConfigMaps(tb testing.TB, api *k8sapi.APIServer, path, prefix string, n int) time.Duration {
	tb.Helper()

	h := k8sserver.New(api)
	start := time.Now()

	for i := range n {
		body := `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"` + prefix + strconv.Itoa(i) + `"}}`
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(tb, http.StatusCreated, rec.Code, rec.Body.String())
	}

	return time.Since(start)
}

// The write path must not scan the objects already stored.
func TestOwnerGC_CreatesStayLinear(t *testing.T) {
	api := k8sapi.NewAPIServer()
	uid, _ := api.RegisterCluster()
	path := "/k8s/" + uid + "/api/v1/namespaces/default/configmaps"

	first := createConfigMaps(t, api, path, "a", 1000)
	createConfigMaps(t, api, path, "b", 4000)
	last := createConfigMaps(t, api, path, "c", 1000)

	t.Logf("first 1000: %s, sixth 1000: %s", first, last)
	// A scan per write makes the sixth batch about eleven times the first.
	assert.Less(t, last, 4*first+500*time.Millisecond)
}

func BenchmarkConfigMapCreate(b *testing.B) {
	api := k8sapi.NewAPIServer()
	uid, _ := api.RegisterCluster()

	createConfigMaps(b, api, "/k8s/"+uid+"/api/v1/namespaces/default/configmaps", "n", b.N)
}
