package kubernetes_test

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/stackshy/cloudemu/v2/config"
	k8sapi "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
)

// TestCronJob_NamedSchedulesFire creates CronJobs with client-go on Thursday
// 2026-01-01, moves the clock to the next Monday and reads the Job each made.
// Schedules follow UTC, also on a machine in another time zone.
func TestCronJob_NamedSchedulesFire(t *testing.T) {
	local := time.Local
	time.Local = time.FixedZone("UTC+05:30", 5*60*60+30*60)

	t.Cleanup(func() { time.Local = local })

	tests := map[string]time.Time{
		"@daily":            time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC),
		"0 9 * JAN thu,Fri": time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC),
		"0 0 ? * SAT":       time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC),
		"0 9 2 1 *":         time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC),
		"0 0 ?/1 * SUN":     time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC),
		"@every 72h":        time.Date(2026, 1, 4, 0, 0, 30, 0, time.UTC),
	}

	for schedule, want := range tests {
		t.Run(schedule, func(t *testing.T) {
			ctx := t.Context()
			clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 30, 0, time.UTC))
			api := k8sapi.NewAPIServer()
			api.SetClock(clock)
			api.SetLifecycleProgression(true)

			uid, _ := api.RegisterCluster()
			ts := httptest.NewServer(k8sserver.New(api))
			t.Cleanup(ts.Close)

			cs, err := kubernetes.NewForConfig(&rest.Config{Host: ts.URL + "/k8s/" + uid})
			require.NoError(t, err)

			batch := cs.BatchV1()

			cj, err := batch.CronJobs("default").Create(ctx, &batchv1.CronJob{
				ObjectMeta: metav1.ObjectMeta{Name: "demo"},
				Spec: batchv1.CronJobSpec{
					Schedule: schedule,
					JobTemplate: batchv1.JobTemplateSpec{Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{
						Spec: corev1.PodSpec{
							RestartPolicy: corev1.RestartPolicyNever,
							Containers:    []corev1.Container{{Name: "c", Image: "busybox"}},
						},
					}}},
				},
			}, metav1.CreateOptions{})
			require.NoError(t, err)

			api.TickAll(ctx)

			jobs, err := batch.Jobs("default").List(ctx, metav1.ListOptions{})
			require.NoError(t, err)
			require.Empty(t, jobs.Items, "no run is due yet")

			clock.Advance(4 * 24 * time.Hour)
			api.TickAll(ctx)

			jobs, err = batch.Jobs("default").List(ctx, metav1.ListOptions{})
			require.NoError(t, err)
			require.Len(t, jobs.Items, 1)

			owner := metav1.GetControllerOf(&jobs.Items[0])
			require.NotNil(t, owner)
			assert.Equal(t, "CronJob", owner.Kind)
			assert.Equal(t, "demo", owner.Name)
			assert.Equal(t, cj.UID, owner.UID)

			cj, err = batch.CronJobs("default").Get(ctx, "demo", metav1.GetOptions{})
			require.NoError(t, err)
			require.NotNil(t, cj.Status.LastScheduleTime)
			assert.True(t, cj.Status.LastScheduleTime.Time.Equal(want), "ran for %s, want %s", cj.Status.LastScheduleTime, want)
		})
	}
}

// A schedule that can't be read is refused on create, apply, patch and update:
// such a CronJob would never run.
func TestCronJob_InvalidScheduleIsRefused(t *testing.T) {
	ctx := t.Context()
	cronJobs := newDelFixture(t).cs.BatchV1().CronJobs("default")

	cronJob := func(name, schedule string) *batchv1.CronJob {
		return &batchv1.CronJob{
			TypeMeta:   metav1.TypeMeta{APIVersion: "batch/v1", Kind: "CronJob"},
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec:       batchv1.CronJobSpec{Schedule: schedule, JobTemplate: batchv1.JobTemplateSpec{Spec: testJob(name).Spec}},
		}
	}

	_, err := cronJobs.Create(ctx, cronJob("existing", "@daily"), metav1.CreateOptions{})
	require.NoError(t, err)

	tests := []struct{ name, schedule, want string }{
		{name: "empty", want: "Required value"},
		{name: "words", schedule: "every day", want: `Invalid value: "every day": cron: expected 5 fields, got 2 in "every day"`},
		{name: "out-of-range", schedule: "99 * * * *", want: `Invalid value: "99 * * * *": cron minute: value 99 out of range [0,59]`},
		{name: "macro", schedule: "@daily"},
		{name: "names", schedule: "0 9 * * MON-FRI"},
		{name: "every", schedule: "@every 1h30m"},
		{name: "every-word", schedule: "@every day", want: `Invalid value: "@every day": cron: invalid @every duration "day"`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			check := func(verb, name string, err error) {
				t.Helper()

				if tc.want == "" {
					require.NoError(t, err, verb)

					return
				}

				require.True(t, apierrors.IsInvalid(err), "%s: got %v", verb, err)
				assert.EqualError(t, err, `CronJob.batch "`+name+`" is invalid: spec.schedule: `+tc.want, verb)
			}

			_, err := cronJobs.Create(ctx, cronJob(tc.name, tc.schedule), metav1.CreateOptions{})
			check("create", tc.name, err)

			applied, err := json.Marshal(cronJob("applied-"+tc.name, tc.schedule))
			require.NoError(t, err)

			_, err = cronJobs.Patch(ctx, "applied-"+tc.name, types.ApplyPatchType, applied, metav1.PatchOptions{FieldManager: "test"})
			check("apply", "applied-"+tc.name, err)

			patch, err := json.Marshal(map[string]any{"spec": map[string]any{"schedule": tc.schedule}})
			require.NoError(t, err)

			_, err = cronJobs.Patch(ctx, "existing", types.MergePatchType, patch, metav1.PatchOptions{})
			check("patch", "existing", err)

			existing, err := cronJobs.Get(ctx, "existing", metav1.GetOptions{})
			require.NoError(t, err)

			existing.Spec.Schedule = tc.schedule
			_, err = cronJobs.Update(ctx, existing, metav1.UpdateOptions{})
			check("update", "existing", err)
		})
	}
}
