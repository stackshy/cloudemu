package kubernetes_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func testJob(name string) *batchv1.Job {
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": name}},
			Spec: corev1.PodSpec{
				RestartPolicy: corev1.RestartPolicyNever,
				Containers:    []corev1.Container{{Name: "c", Image: "busybox"}},
			},
		}},
	}
}

func TestJobSelectorIsGenerated(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	jobs := f.cs.BatchV1().Jobs("default")

	job, err := jobs.Create(ctx, testJob("once"), metav1.CreateOptions{})
	require.NoError(t, err)

	uid := string(job.UID)
	require.NotNil(t, job.Spec.Selector)
	assert.Equal(t, map[string]string{"batch.kubernetes.io/controller-uid": uid}, job.Spec.Selector.MatchLabels)
	assert.Equal(t, map[string]string{
		"app": "once", "job-name": "once", "batch.kubernetes.io/job-name": "once",
		"controller-uid": uid, "batch.kubernetes.io/controller-uid": uid,
	}, job.Spec.Template.Labels)
	assert.Equal(t, map[string]string{"app": "once"}, job.Labels)
	assert.False(t, *job.Spec.ManualSelector)
	assert.Equal(t, int32(6), *job.Spec.BackoffLimit)
	assert.Equal(t, int32(1), *job.Spec.Completions)
	assert.Equal(t, batchv1.TerminatingOrFailed, *job.Spec.PodReplacementPolicy)

	failing := testJob("policy")
	failing.Spec.PodFailurePolicy = &batchv1.PodFailurePolicy{}
	created, err := jobs.Create(ctx, failing, metav1.CreateOptions{})
	require.NoError(t, err)
	assert.Equal(t, batchv1.Failed, *created.Spec.PodReplacementPolicy)

	table := getTable(t, f.base+"/apis/batch/v1/namespaces/default/jobs")
	assert.Equal(t, "batch.kubernetes.io/controller-uid="+uid,
		tableRowByName(t, table, "once")[columnIndex(t, table, "Selector")])

	var own []corev1.Pod

	for _, pod := range f.pods(t) {
		if pod.Labels["batch.kubernetes.io/controller-uid"] == uid {
			own = append(own, pod)
		}
	}

	require.Len(t, own, 1)

	// A replacement that omits the immutable selector keeps it.
	replacement := testJob("once")
	replacement.ResourceVersion = job.ResourceVersion
	updated, err := jobs.Update(ctx, replacement, metav1.UpdateOptions{})
	require.NoError(t, err)
	assert.Equal(t, job.Spec.Selector, updated.Spec.Selector)
	assert.Equal(t, job.Spec.Template.Labels, updated.Spec.Template.Labels)
}

func TestJobUserSelectorNeedsManualSelector(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	jobs := f.cs.BatchV1().Jobs("default")

	bad := testJob("sel")
	bad.Spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{"app": "sel"}}
	_, err := jobs.Create(ctx, bad, metav1.CreateOptions{})
	require.True(t, apierrors.IsInvalid(err), "got %v", err)
	assert.Contains(t, err.Error(), "spec.selector: Invalid value: ")
	assert.Contains(t, err.Error(), `MatchLabels:map[string]string{"app":"sel"`)
	assert.Contains(t, err.Error(), "`selector` not auto-generated")

	manual := true
	bad.Spec.ManualSelector = &manual
	job, err := jobs.Create(ctx, bad, metav1.CreateOptions{})
	require.NoError(t, err)
	assert.Equal(t, bad.Spec.Selector, job.Spec.Selector)
	assert.Equal(t, map[string]string{"app": "sel"}, job.Spec.Template.Labels)

	none := testJob("none")
	none.Spec.ManualSelector = &manual
	_, err = jobs.Create(ctx, none, metav1.CreateOptions{})
	assert.True(t, apierrors.IsInvalid(err), "got %v", err)
}
