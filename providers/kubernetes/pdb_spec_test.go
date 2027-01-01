package kubernetes_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func TestPDBSpecValues(t *testing.T) {
	ctx, pdbs := context.Background(), newDelFixture(t).cs.PolicyV1().PodDisruptionBudgets("default")
	number := func(n int32) *intstr.IntOrString { v := intstr.FromInt32(n); return &v }
	text := func(s string) *intstr.IntOrString { v := intstr.FromString(s); return &v }

	current, err := pdbs.Create(ctx, &policyv1.PodDisruptionBudget{ObjectMeta: metav1.ObjectMeta{Name: "current"}}, metav1.CreateOptions{})
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		minAvailable, maxUnavailable *intstr.IntOrString
		field, message               string
	}{
		"both":             {number(1), number(1), "spec", "cannot be both set"},
		"over 100%":        {text("150%"), nil, "spec.minAvailable", "must not be greater than 100%"},
		"long percentage":  {nil, text("99999999999999999999%"), "spec.maxUnavailable", "must not be greater than 100%"},
		"not a percentage": {nil, text("half"), "spec.maxUnavailable", "a valid percent string"},
		"negative":         {number(-1), nil, "spec.minAvailable", "must be greater than or equal to 0"},
		"number":           {number(0), nil, "", ""},
		"large number":     {nil, number(150), "", ""},
		"half":             {text("50%"), nil, "", ""},
		"all":              {nil, text("100%"), "", ""},
		"neither":          {},
	} {
		t.Run(name, func(t *testing.T) {
			spec := policyv1.PodDisruptionBudgetSpec{MinAvailable: tc.minAvailable, MaxUnavailable: tc.maxUnavailable}
			changed := current.DeepCopy()
			changed.Spec = spec

			_, createErr := pdbs.Create(ctx, &policyv1.PodDisruptionBudget{
				ObjectMeta: metav1.ObjectMeta{Name: "new"}, Spec: spec,
			}, metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}})
			_, updateErr := pdbs.Update(ctx, changed, metav1.UpdateOptions{DryRun: []string{metav1.DryRunAll}})

			for _, err := range []error{createErr, updateErr} {
				if tc.field == "" {
					require.NoError(t, err)

					continue
				}

				require.True(t, apierrors.IsInvalid(err), "got %v", err)

				var status apierrors.APIStatus

				require.ErrorAs(t, err, &status)
				require.Len(t, status.Status().Details.Causes, 1)
				assert.Equal(t, "policy", status.Status().Details.Group)
				assert.Equal(t, tc.field, status.Status().Details.Causes[0].Field)
				assert.Contains(t, status.Status().Details.Causes[0].Message, tc.message)
			}
		})
	}
}
