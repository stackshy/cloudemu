package kubernetes_test

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
)

func historyFor(t *testing.T, root string, owner *unstructured.Unstructured, want ...int64) []appsv1.ControllerRevision {
	t.Helper()
	var list appsv1.ControllerRevisionList
	resp := do(t, http.MethodGet, root+"controllerrevisions?labelSelector=app%3Ddemo", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list revisions: %d", resp.StatusCode)
	}
	mustDecode(t, resp.Body, &list)
	slices.SortFunc(list.Items, func(a, b appsv1.ControllerRevision) int { return int(a.Revision - b.Revision) })
	var got []int64
	for i := range list.Items {
		rev := &list.Items[i]
		if !metav1.IsControlledBy(rev, owner) {
			t.Fatalf("wrong owner: %v", rev.OwnerReferences)
		}
		got = append(got, rev.Revision)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("revisions: got %v want %v", got, want)
	}
	return list.Items
}

func TestControllerRevisionRollback(t *testing.T) {
	for _, kind := range []string{"StatefulSet", "DaemonSet"} {
		t.Run(kind, func(t *testing.T) {
			api, _, base, cleanup := newPoolFixture(t)
			t.Cleanup(cleanup)
			root := base + "/apis/apps/v1/namespaces/default/"
			path := root + map[string]string{"StatefulSet": "statefulsets", "DaemonSet": "daemonsets"}[kind]
			body := fmt.Sprintf(`{"apiVersion":"apps/v1","kind":"%s","metadata":{"name":"demo"},"spec":{
 "revisionHistoryLimit":2,"selector":{"matchLabels":{"app":"demo"}},
 "template":{"metadata":{"labels":{"app":"demo"}},"spec":{"containers":[{"name":"app","image":"v1"}]}}}}`, kind)
			var owner unstructured.Unstructured
			mustDecode(t, do(t, http.MethodPost, path, []byte(body)).Body, &owner)
			path += "/demo"
			historyFor(t, root, &owner, 1)
			wantStatus(t, mergePatch(t, path, `{"metadata":{"annotations":{"note":"unchanged"}}}`), http.StatusOK)
			historyFor(t, root, &owner, 1)
			for _, image := range []string{"v2", "v3"} {
				patch := fmt.Sprintf(`{"spec":{"template":{"spec":{"containers":[{"name":"app","image":"%s"}]}}}}`, image)
				wantStatus(t, mergePatch(t, path, patch), http.StatusOK)
			}
			before := historyFor(t, root, &owner, 1, 2, 3)
			raw, err := snapshottest.Take(t.Context(), api, snapshot.Options{})
			if err != nil {
				t.Fatal(err)
			}
			restoredAPI := kubernetes.NewAPIServer()
			if err := restoredAPI.Restore(t.Context(), raw); err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(k8sserver.New(restoredAPI))
			t.Cleanup(server.Close)
			root = server.URL + root[strings.Index(root, "/k8s/"):]
			path = server.URL + path[strings.Index(path, "/k8s/"):]
			revisions := historyFor(t, root, &owner, 1, 2, 3)
			if !bytes.Equal(before[1].Data.Raw, revisions[1].Data.Raw) {
				t.Fatal("revision patch changed on restore")
			}

			req, err := http.NewRequestWithContext(t.Context(), http.MethodPatch, path, bytes.NewReader(revisions[1].Data.Raw))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/strategic-merge-patch+json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			var restored unstructured.Unstructured
			mustDecode(t, resp.Body, &restored)
			tmpl, _, _ := unstructured.NestedMap(restored.Object, "spec", "template")
			if _, leaked := tmpl["$patch"]; leaked {
				t.Fatal("patch directive leaked into stored template")
			}
			containers, _, _ := unstructured.NestedSlice(tmpl, "spec", "containers")
			if len(containers) != 1 || containers[0].(map[string]any)["image"] != "v2" {
				t.Fatalf("rollback: %v", tmpl)
			}
			after := historyFor(t, root, &owner, 1, 3, 4)
			if after[2].UID != revisions[1].UID {
				t.Fatal("rollback did not reuse the old revision")
			}
			wantStatus(t, mergePatch(t, path, `{"spec":{"revisionHistoryLimit":0}}`), http.StatusOK)
			historyFor(t, root, &owner, 4)
			resp = do(t, http.MethodDelete, path, nil)
			resp.Body.Close()
			historyFor(t, root, &owner)
		})
	}
}

func TestControllerRevisionSeededBeforeFirstChange(t *testing.T) {
	f := newDelFixture(t)
	ctx := t.Context()
	sets := f.cs.AppsV1().StatefulSets("default")
	revisions := f.cs.AppsV1().ControllerRevisions("default")

	var set appsv1.StatefulSet
	set.Name = "db"
	set.Spec.Template.Spec.Containers = []corev1.Container{{Name: "app", Image: "v1"}}
	_, err := sets.Create(ctx, &set, metav1.CreateOptions{})
	require.NoError(t, err)

	// A snapshot from before revisions holds the workload and no history.
	require.NoError(t, revisions.DeleteCollection(ctx, metav1.DeleteOptions{}, metav1.ListOptions{}))

	_, err = sets.Patch(ctx, "db", types.StrategicMergePatchType,
		[]byte(`{"spec":{"template":{"spec":{"containers":[{"name":"app","image":"v2"}]}}}}`), metav1.PatchOptions{})
	require.NoError(t, err)

	list, err := revisions.List(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, list.Items, 2)

	slices.SortFunc(list.Items, func(a, b appsv1.ControllerRevision) int { return int(a.Revision - b.Revision) })
	require.Contains(t, string(list.Items[0].Data.Raw), `"v1"`)
	require.Contains(t, string(list.Items[1].Data.Raw), `"v2"`)
}

func TestControllerRevisionClientGo(t *testing.T) {
	f := newDelFixture(t)
	ctx := t.Context()
	apps := f.cs.AppsV1()
	sets := apps.StatefulSets("default")
	revisions := apps.ControllerRevisions("default")
	var set appsv1.StatefulSet
	set.Name = "db"
	set.Spec.Template.Spec.Containers = append(set.Spec.Template.Spec.Containers, corev1.Container{Name: "app", Image: "nginx"})
	created, err := sets.Create(ctx, &set, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = sets.Patch(ctx, "db", types.MergePatchType, []byte(`{"spec":{"template":{"metadata":null,"spec":{"containers":[{"name":"app","image":"nginx"}]}}}}`), metav1.PatchOptions{})
	require.NoError(t, err)
	current, err := sets.Get(ctx, created.Name, metav1.GetOptions{})
	require.NoError(t, err)
	current.Annotations = map[string]string{"note": "metadata only"}
	_, err = sets.Update(ctx, current, metav1.UpdateOptions{})
	require.NoError(t, err)
	list, err := revisions.List(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, list.Items, 1)
	rev := list.Items[0].DeepCopy()
	require.Equal(t, int64(1), rev.Revision)
	require.Equal(t, created.Status.UpdateRevision, rev.Name)
	rev.Data.Raw = []byte(`{"different":true}`)
	_, err = revisions.Update(ctx, rev, metav1.UpdateOptions{})
	require.True(t, apierrors.IsInvalid(err), "update: %v", err)
	_, err = revisions.Patch(ctx, rev.Name, types.MergePatchType, []byte(`{"data":null}`), metav1.PatchOptions{})
	require.True(t, apierrors.IsInvalid(err), "patch: %v", err)
	saved, err := revisions.Get(ctx, rev.Name, metav1.GetOptions{})
	require.NoError(t, err)
	require.JSONEq(t, string(list.Items[0].Data.Raw), string(saved.Data.Raw))
}
