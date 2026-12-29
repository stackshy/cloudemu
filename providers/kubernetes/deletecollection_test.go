package kubernetes

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func configMapRequest(verb, name, body string) Request {
	return Request{
		Verb: verb, Version: apiVersionV1, Resource: resourceConfigMaps, Namespace: "default", Name: name,
		Body: []byte(body),
	}
}

// Each delete of a typed deletecollection receives the caller's DeleteOptions
// and selectors, and the collection is never paged.
func TestTypedDeleteCollection_ForwardsDeleteOptions(t *testing.T) {
	api := NewAPIServer()
	uid, _ := api.RegisterCluster()
	ctx := context.Background()

	for _, cm := range []struct{ name, app string }{{"a1", "a"}, {"a2", "a"}, {"b1", "b"}} {
		body := `{"metadata":{"name":"` + cm.name + `","labels":{"app":"` + cm.app + `"}}}`
		if _, err := api.Do(ctx, uid, configMapRequest(VerbCreate, "", body)); err != nil {
			t.Fatalf("create %s: %v", cm.name, err)
		}
	}

	deleteAll := func(opts metav1.DeleteOptions) (*Result, error) {
		req := configMapRequest(VerbDeleteCollection, "", "")
		req.Options.LabelSelector = "app=a"
		req.Options.Limit = 1
		req.Options.Delete = opts

		return api.Do(ctx, uid, req)
	}

	res, err := deleteAll(metav1.DeleteOptions{DryRun: []string{metav1.DryRunAll}})
	if err != nil {
		t.Fatalf("dry-run deletecollection: %v", err)
	}

	if list, _ := res.Object.(*corev1.ConfigMapList); list == nil || len(list.Items) != 2 || list.Continue != "" {
		t.Fatalf("deletecollection answer: %+v", res.Object)
	}

	stale := types.UID("u")
	if _, err = deleteAll(metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &stale}}); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("stale precondition: %v", err)
	}

	for _, name := range []string{"a1", "a2", "b1"} {
		if _, err := api.Do(ctx, uid, configMapRequest(VerbGet, name, "")); err != nil {
			t.Fatalf("%s deleted by a dry run or a failed precondition: %v", name, err)
		}
	}

	foreground := metav1.DeletePropagationForeground
	if _, err = deleteAll(metav1.DeleteOptions{PropagationPolicy: &foreground}); err != nil {
		t.Fatalf("deletecollection: %v", err)
	}

	for name, gone := range map[string]bool{"a1": true, "a2": true, "b1": false} {
		if _, err := api.Do(ctx, uid, configMapRequest(VerbGet, name, "")); cerrors.IsNotFound(err) != gone {
			t.Fatalf("%s after deletecollection: %v", name, err)
		}
	}
}
