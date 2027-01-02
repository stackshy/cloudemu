package kubernetes_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admission/v1"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	k8sapi "github.com/stackshy/cloudemu/v2/providers/kubernetes"
)

const cronJobBody = `{"apiVersion":"batch/v1","kind":"CronJob","metadata":{"name":%q},"spec":{"schedule":%q,"jobTemplate":{"spec":{
	"template":{"spec":{"restartPolicy":"Never","containers":[{"name":"c","image":"busybox"}]}}}}}}`

func cronJobRequest(verb, name, schedule string) k8sapi.Request {
	req := k8sapi.Request{Verb: verb, Group: "batch", Version: "v1", Resource: "cronjobs", Namespace: "default", Name: name}
	if verb == k8sapi.VerbCreate {
		req.Name = ""
	}

	if verb != k8sapi.VerbGet {
		req.Body = fmt.Appendf(nil, cronJobBody, name, schedule)
	}

	return req
}

// requireInvalidSchedule checks that err is a 422 whose only cause is spec.schedule.
func requireInvalidSchedule(t *testing.T, err error) {
	t.Helper()

	var invalid *cerrors.Error

	require.ErrorAs(t, err, &invalid)
	assert.Equal(t, "Invalid", invalid.Reason)

	details, ok := invalid.Details.(k8sapi.StatusDetails)
	require.True(t, ok, "details: %T", invalid.Details)
	require.Len(t, details.Causes, 1)
	assert.Equal(t, "spec.schedule", details.Causes[0].Field)
}

func TestCronJob_RefusedUpdateKeepsTheSchedule(t *testing.T) {
	api := k8sapi.NewAPIServer()
	uid, _ := api.RegisterCluster()

	_, err := api.Do(t.Context(), uid, cronJobRequest(k8sapi.VerbCreate, "bad", "every day"))
	requireInvalidSchedule(t, err)

	_, err = api.Do(t.Context(), uid, cronJobRequest(k8sapi.VerbCreate, "good", "@daily"))
	require.NoError(t, err)

	_, err = api.Do(t.Context(), uid, cronJobRequest(k8sapi.VerbUpdate, "good", "99 * * * *"))
	requireInvalidSchedule(t, err)

	got, err := api.Do(t.Context(), uid, cronJobRequest(k8sapi.VerbGet, "good", ""))
	require.NoError(t, err)

	stored, err := json.Marshal(got.Object)
	require.NoError(t, err)
	assert.Contains(t, string(stored), `"schedule":"@daily"`)
}

// The schedule is checked as a mutating webhook leaves it, not as it came in.
func TestCronJob_ScheduleAfterAWebhook(t *testing.T) {
	var schedule string

	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in admissionv1.AdmissionReview
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)

			return
		}

		patchType := admissionv1.PatchTypeJSONPatch
		_ = json.NewEncoder(w).Encode(admissionv1.AdmissionReview{Response: &admissionv1.AdmissionResponse{
			UID: in.Request.UID, Allowed: true, PatchType: &patchType,
			Patch: fmt.Appendf(nil, `[{"op":"replace","path":"/spec/schedule","value":%q}]`, schedule),
		}})
	}))
	defer hook.Close()

	api := k8sapi.NewAPIServer()
	api.SetAdmissionEnabled(true)
	uid, _ := api.RegisterCluster()

	_, err := api.Do(t.Context(), uid, k8sapi.Request{
		Verb: k8sapi.VerbCreate, Group: "admissionregistration.k8s.io", Version: "v1", Resource: "mutatingwebhookconfigurations",
		Body: fmt.Appendf(nil, `{"apiVersion":"admissionregistration.k8s.io/v1","kind":"MutatingWebhookConfiguration","metadata":{"name":"h"},
			"webhooks":[{"name":"h.test","clientConfig":{"url":%q},
			"rules":[{"operations":["CREATE"],"apiGroups":["batch"],"apiVersions":["v1"],"resources":["cronjobs"]}]}]}`, hook.URL),
	})
	require.NoError(t, err)

	schedule = "@daily"
	_, err = api.Do(t.Context(), uid, cronJobRequest(k8sapi.VerbCreate, "filled-in", ""))
	require.NoError(t, err)

	schedule = "every day"
	_, err = api.Do(t.Context(), uid, cronJobRequest(k8sapi.VerbCreate, "broken", "@daily"))
	requireInvalidSchedule(t, err)
}
