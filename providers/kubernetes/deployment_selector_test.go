package kubernetes_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
	assert.Equal(t, http.StatusOK, code, out)
}

func TestDeployment_SelectorExpressions(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)

	for name, tc := range map[string]struct {
		expression metav1.LabelSelectorRequirement
		code       int
		says       string
	}{
		"fits": {
			metav1.LabelSelectorRequirement{Key: "app", Operator: metav1.LabelSelectorOpIn, Values: []string{"fits", "api"}},
			http.StatusCreated, `"app":"fits"`,
		},
		"other": {
			metav1.LabelSelectorRequirement{Key: "app", Operator: metav1.LabelSelectorOpNotIn, Values: []string{"other"}},
			http.StatusUnprocessableEntity, "does not match template",
		},
		"broken": {
			metav1.LabelSelectorRequirement{Key: "app", Operator: "Near", Values: []string{"broken"}},
			http.StatusUnprocessableEntity, "invalid label selector",
		},
	} {
		t.Run(name, func(t *testing.T) {
			dep := makeDeployment(name, 1)
			dep.Spec.Selector = &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{tc.expression}}

			code, out := rawStatus(t, http.MethodPost, base+"/apis/apps/v1/namespaces/default/deployments",
				"application/json", string(mustJSON(t, dep)))
			assert.Equal(t, tc.code, code, out)
			assert.Contains(t, out, tc.says)
		})
	}
}
