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

func TestJobRestartPolicyMustEnd(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()

	const required = `Required value: valid values: "OnFailure", "Never"`

	cases := []struct {
		name          string
		policy        corev1.RestartPolicy
		failurePolicy bool
		want          string
	}{
		{name: "never", policy: corev1.RestartPolicyNever},
		{name: "never-failure-policy", policy: corev1.RestartPolicyNever, failurePolicy: true},
		{name: "on-failure", policy: corev1.RestartPolicyOnFailure},
		{name: "missing", want: required},
		{name: "always", policy: corev1.RestartPolicyAlways, want: required},
		{name: "unknown", policy: "Sometimes", want: `Unsupported value: "Sometimes": supported values: "OnFailure", "Never"`},
		{
			name: "on-failure-failure-policy", policy: corev1.RestartPolicyOnFailure, failurePolicy: true,
			want: `Invalid value: "OnFailure": only "Never" is supported when podFailurePolicy is specified`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			job := testJob(tc.name)
			job.Spec.Template.Spec.RestartPolicy = tc.policy

			if tc.failurePolicy {
				job.Spec.PodFailurePolicy = &batchv1.PodFailurePolicy{Rules: []batchv1.PodFailurePolicyRule{}}
			}

			cron := &batchv1.CronJob{
				ObjectMeta: metav1.ObjectMeta{Name: tc.name},
				Spec:       batchv1.CronJobSpec{Schedule: "@hourly", JobTemplate: batchv1.JobTemplateSpec{Spec: job.Spec}},
			}

			check := func(kind, field string, err error) {
				t.Helper()

				if tc.want == "" {
					require.NoError(t, err)

					return
				}

				require.True(t, apierrors.IsInvalid(err), "got %v", err)
				assert.EqualError(t, err, kind+`.batch "`+tc.name+`" is invalid: `+field+": "+tc.want)
			}

			_, err := f.cs.BatchV1().Jobs("default").Create(ctx, job, metav1.CreateOptions{})
			check("Job", "spec.template.spec.restartPolicy", err)

			_, err = f.cs.BatchV1().CronJobs("default").Create(ctx, cron, metav1.CreateOptions{})
			check("CronJob", "spec.jobTemplate.spec.template.spec.restartPolicy", err)
		})
	}
}
