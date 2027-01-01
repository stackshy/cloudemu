package kubernetes_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// An update is validated like a create: values refused on create are refused
// on patch too, and valid changes still go through.
func TestUpdateValidation_CronJobAndHPA(t *testing.T) {
	ctx := context.Background()
	f := newDelFixture(t)

	cronJobs := f.cs.BatchV1().CronJobs("default")
	cron := &batchv1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Name: "c"},
		Spec: batchv1.CronJobSpec{
			Schedule: "@hourly",
			JobTemplate: batchv1.JobTemplateSpec{Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				RestartPolicy: corev1.RestartPolicyNever,
				Containers:    []corev1.Container{{Name: "c", Image: "busybox"}},
			}}}},
		},
	}

	_, err := cronJobs.Create(ctx, cron, metav1.CreateOptions{})
	require.NoError(t, err)

	_, err = cronJobs.Patch(ctx, "c", types.MergePatchType,
		[]byte(`{"spec":{"jobTemplate":{"spec":{"template":{"spec":{"restartPolicy":"Always"}}}}}}`), metav1.PatchOptions{})
	require.True(t, apierrors.IsInvalid(err), "patch cronjob restartPolicy Always: got %v", err)

	_, err = cronJobs.Patch(ctx, "c", types.MergePatchType,
		[]byte(`{"spec":{"jobTemplate":{"spec":{"template":{"spec":{"restartPolicy":"OnFailure"}}}}}}`), metav1.PatchOptions{})
	require.NoError(t, err)

	hpas := f.cs.AutoscalingV2().HorizontalPodAutoscalers("default")
	two, four := int32(1), int32(4)

	_, err = hpas.Create(ctx, &autoscalingv2.HorizontalPodAutoscaler{
		ObjectMeta: metav1.ObjectMeta{Name: "web"},
		Spec: autoscalingv2.HorizontalPodAutoscalerSpec{
			ScaleTargetRef: autoscalingv2.CrossVersionObjectReference{APIVersion: "apps/v1", Kind: "Deployment", Name: "web"},
			MinReplicas:    &two, MaxReplicas: four,
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	_, err = hpas.Patch(ctx, "web", types.MergePatchType,
		[]byte(`{"spec":{"minReplicas":9,"maxReplicas":2}}`), metav1.PatchOptions{})
	require.True(t, apierrors.IsInvalid(err), "patch hpa maxReplicas below minReplicas: got %v", err)
	assert.ErrorContains(t, err, "must be greater than or equal to `minReplicas`")

	_, err = hpas.Patch(ctx, "web", types.MergePatchType,
		[]byte(`{"spec":{"minReplicas":2,"maxReplicas":6}}`), metav1.PatchOptions{})
	require.NoError(t, err)

	// PUT (replace) goes through the same validation as patch.
	curCron, err := cronJobs.Get(ctx, "c", metav1.GetOptions{})
	require.NoError(t, err)
	badCron := curCron.DeepCopy()
	badCron.Spec.JobTemplate.Spec.Template.Spec.RestartPolicy = corev1.RestartPolicyAlways
	_, err = cronJobs.Update(ctx, badCron, metav1.UpdateOptions{})
	require.True(t, apierrors.IsInvalid(err), "update cronjob restartPolicy Always: got %v", err)

	goodCron := curCron.DeepCopy()
	goodCron.Spec.JobTemplate.Spec.Template.Spec.RestartPolicy = corev1.RestartPolicyOnFailure
	_, err = cronJobs.Update(ctx, goodCron, metav1.UpdateOptions{})
	require.NoError(t, err)

	curHPA, err := hpas.Get(ctx, "web", metav1.GetOptions{})
	require.NoError(t, err)
	badHPA := curHPA.DeepCopy()
	badHPA.Spec.MinReplicas, badHPA.Spec.MaxReplicas = &[]int32{9}[0], 2
	_, err = hpas.Update(ctx, badHPA, metav1.UpdateOptions{})
	require.True(t, apierrors.IsInvalid(err), "update hpa maxReplicas below minReplicas: got %v", err)
	assert.ErrorContains(t, err, "must be greater than or equal to `minReplicas`")

	goodHPA := curHPA.DeepCopy()
	goodHPA.Spec.MinReplicas, goodHPA.Spec.MaxReplicas = &two, 6
	_, err = hpas.Update(ctx, goodHPA, metav1.UpdateOptions{})
	require.NoError(t, err)
}
