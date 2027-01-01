package kubernetes_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admission/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	k8sapi "github.com/stackshy/cloudemu/v2/providers/kubernetes"
)

func TestHPA_ReplicaLimits(t *testing.T) {
	ctx, hpas := context.Background(), newDelFixture(t).cs.AutoscalingV2().HorizontalPodAutoscalers("default")

	const (
		tooLow   = "must be greater than 0"
		belowMin = "must be greater than or equal to `minReplicas`"
	)

	two, five := int32(2), int32(5)

	for name, tc := range map[string]struct {
		minReplicas *int32
		maxReplicas int32
		messages    []string
	}{
		"max below min":   {&five, 2, []string{belowMin}},
		"max is zero":     {nil, 0, []string{tooLow, belowMin}},
		"max is negative": {&two, -1, []string{tooLow, belowMin}},
		"default min":     {nil, 1, nil},
		"max is equal":    {&two, 2, nil},
		"max is greater":  {&two, 5, nil},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := hpas.Create(ctx, &autoscalingv2.HorizontalPodAutoscaler{
				ObjectMeta: metav1.ObjectMeta{Name: strings.ReplaceAll(name, " ", "-")},
				Spec: autoscalingv2.HorizontalPodAutoscalerSpec{
					ScaleTargetRef: autoscalingv2.CrossVersionObjectReference{APIVersion: "apps/v1", Kind: "Deployment", Name: "web"},
					MinReplicas:    tc.minReplicas, MaxReplicas: tc.maxReplicas,
				},
			}, metav1.CreateOptions{})
			if tc.messages == nil {
				require.NoError(t, err)

				return
			}

			require.True(t, apierrors.IsInvalid(err), "got %v", err)

			var status apierrors.APIStatus

			require.ErrorAs(t, err, &status)

			assert.Equal(t, "autoscaling", status.Status().Details.Group)

			causes := status.Status().Details.Causes
			require.Len(t, causes, len(tc.messages))

			for i, message := range tc.messages {
				assert.Equal(t, "spec.maxReplicas", causes[i].Field)
				assert.Contains(t, causes[i].Message, message)
			}
		})
	}

	list, err := hpas.List(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	assert.Len(t, list.Items, 3)
}

// The limits are checked as a mutating webhook leaves them, not as they came in.
func TestHPA_ReplicaLimitsAfterAWebhook(t *testing.T) {
	var maxReplicas int

	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in admissionv1.AdmissionReview
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)

			return
		}

		patchType := admissionv1.PatchTypeJSONPatch
		_ = json.NewEncoder(w).Encode(admissionv1.AdmissionReview{Response: &admissionv1.AdmissionResponse{
			UID: in.Request.UID, Allowed: true, PatchType: &patchType,
			Patch: fmt.Appendf(nil, `[{"op":"replace","path":"/spec/maxReplicas","value":%d}]`, maxReplicas),
		}})
	}))
	defer hook.Close()

	api := k8sapi.NewAPIServer()
	api.SetAdmissionEnabled(true)
	uid, _ := api.RegisterCluster()

	create := func(group, version, resource, namespace, body string) error {
		_, err := api.Do(t.Context(), uid, k8sapi.Request{
			Verb: k8sapi.VerbCreate, Group: group, Version: version, Resource: resource, Namespace: namespace, Body: []byte(body),
		})

		return err
	}

	createHPA := func(name string, sent, patched int) error {
		maxReplicas = patched

		return create("autoscaling", "v2", "horizontalpodautoscalers", "default", fmt.Sprintf(
			`{"apiVersion":"autoscaling/v2","kind":"HorizontalPodAutoscaler","metadata":{"name":%q},"spec":{"minReplicas":5,"maxReplicas":%d}}`,
			name, sent))
	}

	require.ErrorContains(t, createHPA("no-webhook", 2, 5), "must be greater than or equal to `minReplicas`")

	require.NoError(t, create("admissionregistration.k8s.io", "v1", "mutatingwebhookconfigurations", "", fmt.Sprintf(
		`{"apiVersion":"admissionregistration.k8s.io/v1","kind":"MutatingWebhookConfiguration","metadata":{"name":"h"},"webhooks":[{"name":"h.test","clientConfig":{"url":%q},
			"rules":[{"operations":["CREATE"],"apiGroups":["autoscaling"],"apiVersions":["v2"],"resources":["horizontalpodautoscalers"]}]}]}`, hook.URL)))

	require.NoError(t, createHPA("repaired", 2, 5))
	require.ErrorContains(t, createHPA("broken", 5, 0), "must be greater than 0")
}
