package kubernetes

import (
	"context"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	k8sdriver "github.com/stackshy/cloudemu/v2/services/kubernetescluster/driver"
)

// answerField reads a nested string of an engine answer.
func answerField(t *testing.T, res *Result, path ...string) string {
	t.Helper()

	obj, ok := res.Object.(map[string]any)
	if u, isUnstructured := res.Object.(*unstructured.Unstructured); isUnstructured {
		obj, ok = u.Object, true
	}

	if !ok {
		t.Fatalf("answer is a %T", res.Object)
	}

	v, _, _ := unstructured.NestedString(obj, path...)

	return v
}

func TestOpenShiftVirtualResources(t *testing.T) {
	ctx := context.Background()
	api := NewAPIServer()
	uid, _ := api.RegisterClusterWithFlavor(k8sdriver.FlavorOpenShift)
	plain, _ := api.RegisterCluster()

	token, _ := api.mintOAuthToken(uid, loginProvider{name: "test"}, "alice")
	alice := api.OAuthTokenUser(uid, token)

	if alice != "alice" || api.OAuthTokenUser(uid, "other") != "" || api.OAuthTokenUser(plain, token) != "" {
		t.Fatalf("token of alice belongs to %q", alice)
	}

	if _, unknown := api.mintOAuthToken("none", loginProvider{name: "test"}, "alice"); unknown || api.OAuthTokenUser("none", token) != "" {
		t.Fatal("an unknown cluster has OAuth tokens")
	}

	for name, tc := range map[string]struct {
		req     Request
		created bool
		path    []string
		want    string
	}{
		"whoami": {
			Request{Verb: VerbGet, Group: "user.openshift.io", Resource: "users", Name: "~", User: alice},
			false, []string{"metadata", "name"}, "alice",
		},
		"whoami without a token": {
			Request{Verb: VerbGet, Group: "user.openshift.io", Resource: "users", Name: "~"},
			false, []string{"metadata", "name"}, "kubeadmin",
		},
		"self review": {
			Request{Verb: VerbCreate, Group: "authentication.k8s.io", Resource: "selfsubjectreviews", User: alice},
			false, []string{"status", "userInfo", "username"}, "alice",
		},
		"may request a project": {
			Request{Verb: VerbList, Group: "project.openshift.io", Resource: "projectrequests"},
			false, []string{"status"}, "Success",
		},
		"request a project": {
			Request{Verb: VerbCreate, Group: "project.openshift.io", Resource: "projectrequests", Body: []byte(`{"metadata":{"name":"team"}}`)},
			true, []string{"metadata", "name"}, "team",
		},
		"local review": {
			Request{Verb: VerbCreate, Group: "authorization.openshift.io", Resource: "localsubjectaccessreviews", Namespace: "a"},
			false, []string{"namespace"}, "a",
		},
		"review of the namespace in its body": {
			Request{Verb: VerbCreate, Group: "authorization.openshift.io", Resource: "subjectaccessreviews", Body: []byte(`{"namespace":"b"}`)},
			false, []string{"namespace"}, "b",
		},
		"process a template": {
			Request{
				Verb: VerbCreate, Group: "template.openshift.io", Resource: "processedtemplates", Namespace: "a",
				Body: []byte(`{"metadata":{"name":"${N}"},"parameters":[{"name":"N","value":"v"}],"objects":[]}`),
			},
			false, []string{"kind"}, "Template",
		},
	} {
		tc.req.Version = "v1"

		res, err := api.Do(ctx, uid, tc.req)
		if err != nil {
			t.Errorf("%s: %v", name, err)

			continue
		}

		if got := answerField(t, res, tc.path...); got != tc.want || res.Created != tc.created {
			t.Errorf("%s: %v = %q (created %v), want %q", name, tc.path, got, res.Created, tc.want)
		}

		// A Kubernetes cluster has none of them.
		if _, err := api.Do(ctx, plain, tc.req); !cerrors.IsNotFound(err) {
			t.Errorf("%s on a Kubernetes cluster: %v, want NotFound", name, err)
		}
	}
}
