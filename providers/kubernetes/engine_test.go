package kubernetes

import (
	"context"
	"strings"
	"testing"

	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// roleBody is a Role named name, as a client sends it.
func roleBody(name string) string {
	return `{"apiVersion":"rbac.authorization.k8s.io/v1","kind":"Role","metadata":{"name":"` + name + `"}}`
}

func roleRequest(verb, name, body string) Request {
	return Request{
		Verb: verb, Group: apiGroupRBAC, Version: "v1", Resource: "roles", Namespace: "default", Name: name,
		Body: []byte(body),
	}
}

func TestDoGetListCreate(t *testing.T) {
	api := NewAPIServer()
	uid, _ := api.RegisterCluster()
	ctx := context.Background()

	res, err := api.Do(ctx, uid, roleRequest(VerbCreate, "", roleBody("reader")))
	if err != nil || !res.Created {
		t.Fatalf("create: %v, %+v", err, res)
	}

	created, _ := res.Object.(*unstructured.Unstructured)
	if created == nil || created.GetUID() == "" || created.GetResourceVersion() == "" || created.GetKind() != "Role" {
		t.Fatalf("created object: %+v", res.Object)
	}

	res, err = api.Do(ctx, uid, roleRequest(VerbGet, "reader", ""))
	if err != nil || res.Created {
		t.Fatalf("get: %v, %+v", err, res)
	}

	got, _ := res.Object.(*unstructured.Unstructured)
	if got == nil || got.GetUID() != created.GetUID() {
		t.Fatalf("get returned %+v, want uid %s", res.Object, created.GetUID())
	}

	res, err = api.Do(ctx, uid, roleRequest(VerbList, "", ""))
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	list, _ := res.Object.(*unstructured.UnstructuredList)
	if list == nil || len(list.Items) != 1 || list.GetKind() != "RoleList" || list.GetResourceVersion() == "" {
		t.Fatalf("list: %+v", res.Object)
	}

	_, err = api.Do(ctx, uid, roleRequest(VerbCreate, "", roleBody("reader")))
	if !cerrors.IsAlreadyExists(err) || cerrors.ReasonOf(err) != string(metav1.StatusReasonAlreadyExists) {
		t.Fatalf("second create: %v", err)
	}
}

func TestDoErrorsCarryReasonAndDetails(t *testing.T) {
	api := NewAPIServer()
	uid, _ := api.RegisterCluster()
	ctx := context.Background()

	_, err := api.Do(ctx, uid, roleRequest(VerbGet, "missing", ""))
	if !cerrors.IsNotFound(err) || cerrors.ReasonOf(err) != string(metav1.StatusReasonNotFound) {
		t.Fatalf("get missing: %v", err)
	}

	_, err = api.Do(ctx, "no-such-cluster", roleRequest(VerbList, "", ""))
	if !cerrors.IsNotFound(err) {
		t.Fatalf("unknown cluster: %v", err)
	}

	req := roleRequest(VerbCreate, "", roleBody("x"))
	req.Options.DryRun = []string{"Some"}

	_, err = api.Do(ctx, uid, req)

	details, ok := cerrors.DetailOf[StatusDetails](err)
	if cerrors.ReasonOf(err) != string(metav1.StatusReasonInvalid) || !ok || details.Kind != "CreateOptions" || len(details.Causes) == 0 {
		t.Fatalf("invalid dryRun: %v, details %+v", err, details)
	}

	req = roleRequest(VerbPatch, "missing", `{}`)
	req.PatchType = "application/merge-patch+json"

	if _, err = api.Do(ctx, uid, req); !cerrors.IsNotFound(err) {
		t.Fatalf("patch missing: %v", err)
	}

	if _, err = api.Do(ctx, uid, roleRequest("head", "", "")); cerrors.ReasonOf(err) != string(metav1.StatusReasonMethodNotAllowed) {
		t.Fatalf("head: %v", err)
	}
}

func TestDoDryRunCreatePersistsNothing(t *testing.T) {
	api := NewAPIServer()
	uid, _ := api.RegisterCluster()
	ctx := context.Background()

	req := roleRequest(VerbCreate, "", roleBody("ghost"))
	req.Options.DryRun = []string{metav1.DryRunAll}

	if res, err := api.Do(ctx, uid, req); err != nil || !res.Created {
		t.Fatalf("dry-run create: %v", err)
	}

	if _, err := api.Do(ctx, uid, roleRequest(VerbGet, "ghost", "")); !cerrors.IsNotFound(err) {
		t.Fatalf("dry-run create stored the object: %v", err)
	}
}

// The typed kinds answer through Do: objects, lists, subresources, metrics
// and SubjectAccessReview, with no HTTP request.
func TestDoTypedKinds(t *testing.T) {
	api := NewAPIServer()
	uid, _ := api.RegisterCluster()
	ctx := context.Background()

	pod := Request{
		Verb: VerbCreate, Version: apiVersionV1, Resource: resourcePods, Namespace: "default",
		Body: []byte(`{"metadata":{"name":"web"},"spec":{"containers":[{"name":"app","image":"nginx"}]}}`),
	}

	res, err := api.Do(ctx, uid, pod)
	if err != nil || !res.Created {
		t.Fatalf("create pod: %v", err)
	}

	if created, _ := res.Object.(*corev1.Pod); created == nil || created.UID == "" {
		t.Fatalf("created pod: %+v", res.Object)
	}

	pod.Verb, pod.Body = VerbList, nil

	res, err = api.Do(ctx, uid, pod)
	if list, _ := res.Object.(*corev1.PodList); err != nil || list == nil || len(list.Items) != 1 || list.ResourceVersion == "" {
		t.Fatalf("list pods: %v, %+v", err, res)
	}

	pod.Verb, pod.Name, pod.Subresource = VerbGet, "web", subresourcePodLog

	res, err = api.Do(ctx, uid, pod)
	if text, _ := res.Object.(string); err != nil || !strings.Contains(text, `container "app"`) {
		t.Fatalf("pod log: %v, %+v", err, res)
	}

	pod.Subresource = subresourcePodPortForward
	if _, err = api.Do(ctx, uid, pod); cerrors.GetCode(err) != cerrors.Unimplemented {
		t.Fatalf("portforward: %v", err)
	}

	pod.Verb, pod.Subresource = VerbCreate, subresourceEviction

	res, err = api.Do(ctx, uid, pod)
	if err != nil || !res.Created {
		t.Fatalf("evict: %v", err)
	}

	pod.Verb, pod.Subresource = VerbGet, ""
	if _, err = api.Do(ctx, uid, pod); !cerrors.IsNotFound(err) {
		t.Fatalf("get evicted pod: %v", err)
	}

	res, err = api.Do(ctx, uid, Request{Verb: VerbList, Group: apiGroupMetrics, Version: apiVersionMetrics, Resource: "nodes"})
	if m, _ := res.Object.(map[string]any); err != nil || m["kind"] != "NodeMetricsList" {
		t.Fatalf("node metrics: %v, %+v", err, res)
	}

	res, err = api.Do(ctx, uid, Request{
		Verb: VerbCreate, Group: apiGroupAuthorization, Version: apiVersionV1, Resource: resourceSubjectAccessReviews,
		Body: []byte(`{"spec":{"user":"nobody","resourceAttributes":{"verb":"get","resource":"pods"}}}`),
	})
	if sar, _ := res.Object.(*authorizationv1.SubjectAccessReview); err != nil || !res.Created || sar == nil || sar.Status.Allowed {
		t.Fatalf("subjectaccessreview: %v, %+v", err, res)
	}
}

// TestNotFoundDetails: a missing or duplicate object of a typed and of a
// registry kind names its resource, group and name the way apimachinery does.
func TestNotFoundDetails(t *testing.T) {
	api := NewAPIServer()
	uid, _ := api.RegisterCluster()

	for _, tt := range []struct {
		group, version, resource string
		clusterScoped            bool
		qualified                string
	}{
		{"", "v1", "configmaps", false, "configmaps"},
		{"", "v1", "secrets", false, "secrets"},
		{"", "v1", "services", false, "services"},
		{"", "v1", "serviceaccounts", false, "serviceaccounts"},
		{"", "v1", "pods", false, "pods"},
		{"", "v1", "endpoints", false, "endpoints"},
		{"", "v1", "namespaces", true, "namespaces"},
		{"", "v1", "nodes", true, "nodes"},
		{apiGroupApps, "v1", "deployments", false, "deployments.apps"},
		{apiGroupPolicy, "v1", "poddisruptionbudgets", false, "poddisruptionbudgets.policy"},
		{apiGroupApps, "v1", "statefulsets", false, "statefulsets.apps"},
		{apiGroupRBAC, "v1", "roles", false, "roles.rbac.authorization.k8s.io"},
	} {
		t.Run(tt.resource, func(t *testing.T) {
			verbs := []string{VerbGet, VerbDelete}
			if tt.resource == resourceEndpoints {
				verbs = verbs[:1] // the engine owns endpoints; a client only reads them
			}

			for _, verb := range verbs {
				req := Request{Verb: verb, Group: tt.group, Version: tt.version, Resource: tt.resource, Name: "nope"}
				if !tt.clusterScoped {
					req.Namespace = "default"
				}

				_, err := api.Do(t.Context(), uid, req)
				wantObjectError(t, err, cerrors.NotFound, tt.qualified+` "nope" not found`, StatusDetails{
					Name: "nope", Group: tt.group, Kind: tt.resource,
				})
			}
		})
	}

	t.Run("already exists", func(t *testing.T) {
		create := roleRequest(VerbCreate, "", roleBody("reader"))
		if _, err := api.Do(t.Context(), uid, create); err != nil {
			t.Fatal(err)
		}

		_, err := api.Do(t.Context(), uid, create)
		wantObjectError(t, err, cerrors.AlreadyExists, `roles.rbac.authorization.k8s.io "reader" already exists`, StatusDetails{
			Name: "reader", Group: apiGroupRBAC, Kind: "roles",
		})
	})
}

func wantObjectError(t *testing.T, err error, code cerrors.Code, msg string, want StatusDetails) {
	t.Helper()

	if cerrors.GetCode(err) != code || cerrors.Message(err) != msg {
		t.Fatalf("got %v, want %s: %s", err, code, msg)
	}

	if d, _ := cerrors.DetailOf[StatusDetails](err); d.Name != want.Name || d.Group != want.Group || d.Kind != want.Kind {
		t.Fatalf("details %+v, want %+v", d, want)
	}
}
