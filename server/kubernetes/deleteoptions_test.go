package kubernetes_test

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

func widgetClient(ctx context.Context, t *testing.T, dyn dynamic.Interface) dynamic.ResourceInterface {
	t.Helper()

	crds := dyn.Resource(schema.GroupVersionResource{
		Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions",
	})
	_, err := crds.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apiextensions.k8s.io/v1", "kind": "CustomResourceDefinition",
		"metadata": map[string]any{"name": "widgets.example.com"},
		"spec": map[string]any{
			"group": "example.com", "scope": "Namespaced",
			"names":    map[string]any{"plural": "widgets", "kind": "Widget"},
			"versions": []any{map[string]any{"name": "v1", "served": true, "storage": true}},
		},
	}}, metav1.CreateOptions{})
	requireNoErr(t, err)

	return dyn.Resource(schema.GroupVersionResource{Group: "example.com", Version: "v1", Resource: "widgets"}).
		Namespace(selectorNS)
}

// client-go states dryRun in the DeleteOptions body, which must not delete.
func TestDelete_BodyDryRunAndPreconditions(t *testing.T) {
	ctx := context.Background()
	cs, dyn := selectorClients(t)
	kinds := selectorKinds(cs)
	widgets := widgetClient(ctx, t, dyn)
	meta := metav1.ObjectMeta{Name: "d1", Labels: map[string]string{"app": "a"}}

	for _, name := range []string{"configmaps", "statefulsets"} {
		requireNoErr(t, kinds[name].create(ctx, meta))
	}

	_, err := widgets.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "example.com/v1", "kind": "Widget",
		"metadata": map[string]any{"name": "d1", "labels": map[string]any{"app": "a"}},
	}}, metav1.CreateOptions{})
	requireNoErr(t, err)

	cms, sts := cs.CoreV1().ConfigMaps(selectorNS), cs.AppsV1().StatefulSets(selectorNS)
	stale, staleRV := types.UID("stale"), "1"
	dry := metav1.DeleteOptions{DryRun: []string{metav1.DryRunAll}}
	wrongUID := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &stale}}
	wrongRV := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{ResourceVersion: &staleRV}}
	selected := metav1.ListOptions{LabelSelector: "app=a"}

	deletes := map[string]struct {
		one  func(metav1.DeleteOptions) error
		many func(metav1.DeleteOptions) error
		get  func() error
	}{
		"configmaps": {
			one:  func(o metav1.DeleteOptions) error { return cms.Delete(ctx, "d1", o) },
			many: func(o metav1.DeleteOptions) error { return cms.DeleteCollection(ctx, o, selected) },
			get:  func() error { _, err := cms.Get(ctx, "d1", metav1.GetOptions{}); return err },
		},
		"statefulsets": {
			one:  func(o metav1.DeleteOptions) error { return sts.Delete(ctx, "d1", o) },
			many: func(o metav1.DeleteOptions) error { return sts.DeleteCollection(ctx, o, selected) },
			get:  func() error { _, err := sts.Get(ctx, "d1", metav1.GetOptions{}); return err },
		},
		"custom": {
			one:  func(o metav1.DeleteOptions) error { return widgets.Delete(ctx, "d1", o) },
			many: func(o metav1.DeleteOptions) error { return widgets.DeleteCollection(ctx, o, selected) },
			get:  func() error { _, err := widgets.Get(ctx, "d1", metav1.GetOptions{}); return err },
		},
	}

	for kind, d := range deletes {
		requireNoErr(t, d.one(dry))
		requireNoErr(t, d.many(dry))

		for _, opts := range []metav1.DeleteOptions{wrongUID, wrongRV} {
			if err := d.one(opts); !apierrors.IsConflict(err) {
				t.Errorf("%s single: got %v, want Conflict", kind, err)
			}

			if err := d.many(opts); !apierrors.IsConflict(err) {
				t.Errorf("%s collection: got %v, want Conflict", kind, err)
			}
		}

		if err := d.get(); err != nil {
			t.Fatalf("%s: object deleted by a dry run or failed precondition: %v", kind, err)
		}

		requireNoErr(t, d.one(metav1.DeleteOptions{}))

		if err := d.get(); !apierrors.IsNotFound(err) {
			t.Errorf("%s: got %v after delete, want NotFound", kind, err)
		}
	}
}

func TestEvict_BodyDryRunKeepsPod(t *testing.T) {
	ctx := context.Background()
	cs, _ := selectorClients(t)
	pods := cs.CoreV1().Pods(selectorNS)

	_, err := pods.Create(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p1"}, Spec: podSpec()}, metav1.CreateOptions{})
	requireNoErr(t, err)

	requireNoErr(t, pods.EvictV1(ctx, &policyv1.Eviction{
		ObjectMeta:    metav1.ObjectMeta{Name: "p1", Namespace: selectorNS},
		DeleteOptions: &metav1.DeleteOptions{DryRun: []string{metav1.DryRunAll}},
	}))

	_, err = pods.Get(ctx, "p1", metav1.GetOptions{})
	requireNoErr(t, err)
}
