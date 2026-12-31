package kubernetes_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
)

func TestDeployment_SelectorMustMatchTemplate(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	all := base + "/apis/apps/v1/namespaces/default/deployments"
	one := all + "/web"

	wrong := makeDeployment("web", 1)
	wrong.Spec.Template.Labels = map[string]string{"app": "api"}

	refused := func(t *testing.T, method, url, contentType, body string) {
		t.Helper()

		code, out := rawStatus(t, method, url, contentType, body)
		require.Equal(t, http.StatusUnprocessableEntity, code, out)

		var st metav1.Status
		require.NoError(t, json.Unmarshal([]byte(out), &st))
		assert.Equal(t, metav1.StatusReasonInvalid, st.Reason)
		assert.Equal(t, "Deployment.apps \"web\" is invalid: spec.template.metadata.labels: Invalid value: "+
			"map[string]string{\"app\":\"api\"}: `selector` does not match template `labels`", st.Message)
		require.NotNil(t, st.Details)
		require.Len(t, st.Details.Causes, 1)
		assert.Equal(t, "spec.template.metadata.labels", st.Details.Causes[0].Field)
	}

	const (
		apply = "application/apply-patch+yaml"
		merge = "application/merge-patch+json"
	)

	body := string(mustJSON(t, wrong))

	refused(t, http.MethodPost, all, "application/json", body)
	refused(t, http.MethodPost, all+"?dryRun=All", "application/json", body)
	refused(t, http.MethodPatch, one+"?fieldManager=test", apply, body)

	code, out := rawStatus(t, http.MethodGet, one, "", "")
	require.Equal(t, http.StatusNotFound, code, out)

	code, out = rawStatus(t, http.MethodPost, all, "application/json", string(mustJSON(t, makeDeployment("web", 1))))
	require.Equal(t, http.StatusCreated, code, out)

	refused(t, http.MethodPut, one, "application/json", body)
	refused(t, http.MethodPatch, one, merge, `{"spec":{"template":{"metadata":{"labels":{"app":"api"}}}}}`)
	refused(t, http.MethodPatch, one+"?fieldManager=test&force=true", apply, body)

	code, out = rawStatus(t, http.MethodGet, one, "", "")
	require.Equal(t, http.StatusOK, code, out)
	assert.NotContains(t, out, `"app":"api"`)

	// More labels than the selector asks for are fine.
	code, out = rawStatus(t, http.MethodPatch, one, merge, `{"spec":{"template":{"metadata":{"labels":{"tier":"front"}}}}}`)
	require.Equal(t, http.StatusOK, code, out)

	var patched appsv1.Deployment
	require.NoError(t, json.Unmarshal([]byte(out), &patched))
	assert.Equal(t, map[string]string{"app": "web", "tier": "front"}, patched.Spec.Template.Labels)
}

// TestDeployment_SelectorRefusedByProvider asks the provider without HTTP.
func TestDeployment_SelectorRefusedByProvider(t *testing.T) {
	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterCluster()

	do := func(verb, name string, dep *appsv1.Deployment) error {
		req := kubernetes.Request{
			Verb: verb, Group: "apps", Version: "v1", Resource: "deployments", Namespace: "default", Name: name,
		}
		if dep != nil {
			req.Body = mustJSON(t, dep)
		}

		_, err := api.Do(t.Context(), uid, req)

		return err
	}

	empty := makeDeployment("web", 1)
	empty.Spec.Selector = &metav1.LabelSelector{}

	wrong := makeDeployment("web", 1)
	wrong.Spec.Template.Labels = map[string]string{"app": "api"}

	for says, dep := range map[string]*appsv1.Deployment{
		"empty selector is invalid for deployment":    empty,
		"`selector` does not match template `labels`": wrong,
	} {
		err := do(kubernetes.VerbCreate, "", dep)
		require.ErrorContains(t, err, says)
		assert.True(t, cerrors.IsInvalidArgument(err))
	}

	assert.True(t, cerrors.IsNotFound(do(kubernetes.VerbGet, "web", nil)), "nothing is stored")
}

func TestDeployment_SelectorExpressions(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	for name, tc := range map[string]struct {
		expression metav1.LabelSelectorRequirement
		code       int
		says       []string
	}{
		"fits": {
			metav1.LabelSelectorRequirement{Key: "app", Operator: metav1.LabelSelectorOpIn, Values: []string{"fits", "api"}},
			http.StatusCreated, []string{`"app":"fits"`},
		},
		"other": {
			metav1.LabelSelectorRequirement{Key: "app", Operator: metav1.LabelSelectorOpNotIn, Values: []string{"other"}},
			http.StatusUnprocessableEntity, []string{"does not match template"},
		},
		"broken": {
			metav1.LabelSelectorRequirement{Key: "app", Operator: "Near", Values: []string{"broken"}},
			http.StatusUnprocessableEntity,
			[]string{`"field":"spec.selector.matchExpressions[0].operator"},{`, "invalid label selector"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dep := makeDeployment(name, 1)
			dep.Spec.Selector = &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{tc.expression}}

			code, out := rawStatus(t, http.MethodPost, base+"/apis/apps/v1/namespaces/default/deployments",
				"application/json", string(mustJSON(t, dep)))
			assert.Equal(t, tc.code, code, out)

			for _, says := range tc.says {
				assert.Contains(t, out, says)
			}
		})
	}
}
