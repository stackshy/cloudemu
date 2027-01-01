package kubernetes

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	admissionv1 "k8s.io/api/admission/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// TestWebhookRunsWithoutTheLock: while a webhook reviews a patch, other
// requests and a snapshot of the cluster go on. When one of them changes the
// object, the webhook is asked again and neither change is lost.
func TestWebhookRunsWithoutTheLock(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	api := NewAPIServer()
	api.SetAdmissionEnabled(true)
	uid, _ := api.RegisterCluster()

	do := func(verb, name, body string) (*unstructured.Unstructured, error) {
		res, err := api.Do(ctx, uid, Request{
			Verb: verb, Group: apiGroupBatch, Version: apiVersionV1, Resource: "jobs", Namespace: "default", Name: name,
			PatchType: "application/merge-patch+json", Body: []byte(body),
		})
		if err != nil {
			return nil, err
		}

		obj, _ := res.Object.(*unstructured.Unstructured)

		return obj, nil
	}

	var calls atomic.Int32

	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 2 { // the first review of the patch
			if _, err := api.Snapshot(ctx, snapshot.Options{}); err != nil {
				t.Errorf("snapshot during a review: %v", err)
			}

			if _, err := do(VerbUpdate, "j", `{"apiVersion":"batch/v1","kind":"Job","metadata":{"name":"j","labels":{"other":"kept"}},"spec":{"suspend":true}}`); err != nil {
				t.Errorf("update during a review: %v", err)
			}
		}

		var in admissionv1.AdmissionReview
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}

		patchType := admissionv1.PatchTypeJSONPatch
		_ = json.NewEncoder(w).Encode(admissionv1.AdmissionReview{Response: &admissionv1.AdmissionResponse{
			UID: in.Request.UID, Allowed: true, PatchType: &patchType,
			Patch: []byte(`[{"op":"add","path":"/metadata/annotations","value":{"hook":"seen"}}]`),
		}})
	}))
	defer hook.Close()

	_, err := api.Do(ctx, uid, Request{
		Verb: VerbCreate, Group: apiGroupAdmissionRegistration, Version: apiVersionV1, Resource: pluralMutatingWebhooks,
		Body: fmt.Appendf(nil, `{"apiVersion":"admissionregistration.k8s.io/v1","kind":"MutatingWebhookConfiguration","metadata":{"name":"h"},"webhooks":[{"name":"h.test","clientConfig":{"url":%q},
			"rules":[{"operations":["CREATE","PATCH","UPDATE"],"apiGroups":["batch"],"apiVersions":["v1"],"resources":["jobs"]}]}]}`, hook.URL),
	})
	if err != nil {
		t.Fatal(err)
	}

	// A new Job's selector holds its UID, which must be the one of the review.
	created, err := do(VerbCreate, "", `{"apiVersion":"batch/v1","kind":"Job","metadata":{"name":"j"},"spec":{"suspend":true,"template":{"spec":{"restartPolicy":"Never"}}}}`)
	if err != nil {
		t.Fatal(err)
	}

	if created.GetAnnotations()["hook"] != "seen" || calls.Load() != 1 {
		t.Fatalf("after %d reviews the created Job has annotations %v, want the webhook's after one", calls.Load(), created.GetAnnotations())
	}

	patched, err := do(VerbPatch, "j", `{"metadata":{"labels":{"mine":"kept"}}}`)
	if err != nil {
		t.Fatal(err)
	}

	if l := patched.GetLabels(); l["mine"] != "kept" || l["other"] != "kept" || patched.GetAnnotations()["hook"] != "seen" {
		t.Fatalf("patched Job has labels %v and annotations %v, want both changes and the webhook's", l, patched.GetAnnotations())
	}

	if patched.GetUID() != created.GetUID() {
		t.Fatalf("the patch changed the UID from %s to %s", created.GetUID(), patched.GetUID())
	}
}
