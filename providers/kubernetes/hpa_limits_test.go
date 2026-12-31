package kubernetes_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
