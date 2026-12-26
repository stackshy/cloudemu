package containerapps_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/azure/containerapps"
)

const jobNm = "job-1"

func clockMock() (*containerapps.Mock, *config.FakeClock) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 10, 0, 30, 0, time.UTC))

	return containerapps.New(&config.Options{Clock: clock}), clock
}

func jobInput(envID string, cfg containerapps.JobConfiguration) *containerapps.JobInput {
	if cfg.ReplicaTimeout == 0 {
		cfg.ReplicaTimeout = 300
	}

	return &containerapps.JobInput{
		Location: region, EnvironmentID: envID, Configuration: cfg,
		Template: containerapps.JobTemplate{Containers: []containerapps.JobContainer{{
			Container: containerapps.Container{Name: "main", Image: "busybox"}, Command: []string{"date"},
		}}},
	}
}

func mustJob(t *testing.T, m *containerapps.Mock, in *containerapps.JobInput) containerapps.Job {
	t.Helper()

	job, _, err := m.CreateOrUpdateJob(context.Background(), sub, rg, jobNm, in)
	if err != nil {
		t.Fatalf("CreateOrUpdateJob: %v", err)
	}

	return job
}

func scheduled(expr string) containerapps.JobConfiguration {
	return containerapps.JobConfiguration{
		TriggerType:           containerapps.TriggerSchedule,
		ScheduleTriggerConfig: &containerapps.JobSchedule{CronExpression: expr},
	}
}

func executions(t *testing.T, m *containerapps.Mock) []containerapps.JobExecution {
	t.Helper()

	execs, err := m.ListJobExecutions(context.Background(), sub, rg, jobNm)
	if err != nil {
		t.Fatalf("ListJobExecutions: %v", err)
	}

	return execs
}

func TestAppAndJobNeedEnvironment(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	env := mustEnv(t, m)
	ghost := strings.Replace(env.ARMID(), envNm, "ghost", 1)

	for name, in := range map[string]struct{ env, location string }{
		"missing":      {ghost, region},
		"not an id":    {"prod-env", region},
		"other region": {env.ARMID(), "westus"},
	} {
		_, _, err := m.CreateOrUpdateApp(ctx, sub, rg, appNm, &containerapps.AppInput{Location: in.location, EnvironmentID: in.env})
		if !cerrors.IsNotFound(err) || cerrors.Message(err) != "Environment "+in.env+" was not found." {
			t.Errorf("%s: app error = %v", name, err)
		}

		job := jobInput(in.env, containerapps.JobConfiguration{})
		job.Location = in.location

		if _, _, err = m.CreateOrUpdateJob(ctx, sub, rg, jobNm, job); !cerrors.IsNotFound(err) {
			t.Errorf("%s: job error = %v", name, err)
		}
	}

	if _, _, err := m.CreateOrUpdateApp(ctx, sub, "rg-2", appNm, &containerapps.AppInput{
		Location: "East US", EnvironmentID: strings.ToUpper(env.ARMID()),
	}); err != nil {
		t.Errorf("app in another group, other casing: %v", err)
	}
}

func TestDeleteEnvironmentInUse(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	env := mustEnv(t, m)

	mustApp(t, m, &containerapps.AppInput{Location: region, EnvironmentID: env.ARMID()})
	mustJob(t, m, jobInput(env.ARMID(), containerapps.JobConfiguration{}))

	_, err := m.DeleteEnvironment(ctx, sub, rg, envNm)
	want := "The specified environment env-1 cannot be deleted because it still contains 2 ContainerApps"

	if !cerrors.IsFailedPrecondition(err) || cerrors.Message(err) != want {
		t.Fatalf("delete with an app and a job = %v", err)
	}

	_, _ = m.DeleteApp(ctx, sub, rg, appNm)

	if _, err = m.DeleteEnvironment(ctx, sub, rg, envNm); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("delete with a job = %v", err)
	}

	_, _ = m.DeleteJob(ctx, sub, rg, jobNm)

	if existed, err := m.DeleteEnvironment(ctx, sub, rg, envNm); err != nil || !existed {
		t.Fatalf("delete an empty environment = %v, %v", existed, err)
	}
}

func TestPurgeKeepsEnvironmentUsedElsewhere(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	env := mustEnv(t, m)

	mustJob(t, m, jobInput(env.ARMID(), containerapps.JobConfiguration{}))

	if _, _, err := m.CreateOrUpdateApp(ctx, sub, "rg-2", appNm, &containerapps.AppInput{EnvironmentID: env.ARMID()}); err != nil {
		t.Fatal(err)
	}

	if err := m.PurgeResourceGroup(ctx, sub, rg); err == nil {
		t.Fatal("purge should report the environment another group uses")
	}

	if _, err := m.GetJob(ctx, sub, rg, jobNm); !cerrors.IsNotFound(err) {
		t.Errorf("job after purge: %v", err)
	}

	if err := m.PurgeResourceGroup(ctx, sub, "rg-2"); err != nil {
		t.Fatal(err)
	}

	if err := m.PurgeResourceGroup(ctx, sub, rg); err != nil {
		t.Fatalf("purge once unused: %v", err)
	}
}

func TestJobConfigurationRules(t *testing.T) {
	m := newMock()
	env := mustEnv(t, m)

	for name, cfg := range map[string]containerapps.JobConfiguration{
		"no cron":       {TriggerType: containerapps.TriggerSchedule},
		"bad cron":      scheduled("61 * * * *"),
		"six fields":    scheduled("0 0 * * * *"),
		"bad trigger":   {TriggerType: "Webhook"},
		"zero timeout ": {ReplicaTimeout: -1},
	} {
		_, _, err := m.CreateOrUpdateJob(context.Background(), sub, rg, jobNm, jobInput(env.ARMID(), cfg))
		if !cerrors.IsInvalidArgument(err) {
			t.Errorf("%s: err = %v, want InvalidArgument", name, err)
		}
	}

	job := mustJob(t, m, jobInput(env.ARMID(), containerapps.JobConfiguration{}))
	if c := job.Configuration; c.TriggerType != "Manual" || *c.ManualTriggerConfig.Parallelism != 1 ||
		*c.ManualTriggerConfig.ReplicaCompletionCount != 1 {
		t.Errorf("manual defaults = %+v", c)
	}

	job = mustJob(t, m, jobInput(env.ARMID(), containerapps.JobConfiguration{TriggerType: containerapps.TriggerEvent}))
	if s := job.Configuration.EventTriggerConfig.Scale; *s.PollingInterval != 30 || *s.MinExecutions != 0 || *s.MaxExecutions != 100 {
		t.Errorf("event defaults = %+v", s)
	}
}

func TestJobExecutionLifecycle(t *testing.T) {
	m, clock := clockMock()
	ctx := context.Background()
	env := mustEnv(t, m)
	mustJob(t, m, jobInput(env.ARMID(), containerapps.JobConfiguration{}))

	first, err := m.StartJob(ctx, sub, rg, jobNm, nil)
	if err != nil || first.Status != containerapps.ExecutionRunning || !first.EndTime.IsZero() {
		t.Fatalf("StartJob = %+v, %v", first, err)
	}

	clock.Advance(time.Minute)

	got, err := m.GetJobExecution(ctx, sub, rg, jobNm, strings.ToUpper(first.Name))
	if err != nil || got.Status != containerapps.ExecutionSucceeded || got.EndTime.IsZero() {
		t.Fatalf("after a minute = %+v, %v", got, err)
	}

	second, err := m.StartJob(ctx, sub, rg, jobNm, &containerapps.JobTemplate{Containers: []containerapps.JobContainer{{
		Container: containerapps.Container{Name: "main", Image: "alpine"},
	}}})
	if err != nil || second.Template.Containers[0].Image != "alpine" {
		t.Fatalf("StartJob with an override = %+v, %v", second, err)
	}

	stopped, err := m.StopJob(ctx, sub, rg, jobNm)
	if err != nil || len(stopped) != 1 || stopped[0].Name != second.Name || stopped[0].Status != containerapps.ExecutionStopped {
		t.Fatalf("StopJob = %+v, %v", stopped, err)
	}

	if err = m.StopJobExecution(ctx, sub, rg, jobNm, first.Name); err != nil {
		t.Fatal(err)
	}

	execs := executions(t, m)
	if len(execs) != 2 || execs[0].Name != second.Name || execs[1].Status != containerapps.ExecutionSucceeded {
		t.Fatalf("executions = %+v, want newest first and the finished one kept", execs)
	}

	if err = m.StopJobExecution(ctx, sub, rg, jobNm, "ghost"); !cerrors.IsNotFound(err) {
		t.Errorf("stop a missing execution = %v", err)
	}
}

func TestScheduledJobFollowsClock(t *testing.T) {
	m, clock := clockMock() // 10:00:30
	env := mustEnv(t, m)
	mustJob(t, m, jobInput(env.ARMID(), scheduled("*/15 * * * *")))

	if n := len(executions(t, m)); n != 0 {
		t.Fatalf("%d executions right after create", n)
	}

	clock.Advance(30 * time.Minute) // 10:30:30

	execs := executions(t, m)
	if len(execs) != 2 || execs[0].StartTime.Format("15:04:05") != "10:30:00" || execs[1].StartTime.Format("15:04") != "10:15" {
		t.Fatalf("executions at 10:30 = %+v", execs)
	}

	if n := len(executions(t, m)); n != 2 {
		t.Fatalf("a second read gave %d executions", n)
	}

	// 10:45 is due under the old schedule, later runs follow the new one.
	clock.Advance(15 * time.Minute)
	mustJob(t, m, jobInput(env.ARMID(), scheduled("0 12 * * *")))
	clock.Advance(2 * time.Hour)

	execs = executions(t, m)
	if len(execs) != 4 || execs[0].StartTime.Hour() != 12 || execs[1].StartTime.Format("15:04") != "10:45" {
		t.Fatalf("executions after the schedule changed = %+v", execs)
	}
}

// Reading the executions again must not record a stopped run a second time.
func TestStoppedScheduledRunStaysStopped(t *testing.T) {
	m, clock := clockMock() // 10:00:30
	ctx := context.Background()
	env := mustEnv(t, m)
	mustJob(t, m, jobInput(env.ARMID(), scheduled("*/15 * * * *")))
	clock.Advance(14*time.Minute + 35*time.Second) // 10:15:05

	stopped, err := m.StopJob(ctx, sub, rg, jobNm)
	if err != nil || len(stopped) != 1 {
		t.Fatalf("StopJob = %+v, %v", stopped, err)
	}

	clock.Advance(time.Minute)

	if execs := executions(t, m); len(execs) != 1 || execs[0].Status != containerapps.ExecutionStopped {
		t.Fatalf("executions = %+v, want the stopped run", execs)
	}
}

func TestDeleteJobDeletesExecutions(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	env := mustEnv(t, m)
	in := jobInput(env.ARMID(), containerapps.JobConfiguration{})
	mustJob(t, m, in)

	if _, err := m.StartJob(ctx, sub, rg, jobNm, nil); err != nil {
		t.Fatal(err)
	}

	if existed, err := m.DeleteJob(ctx, sub, rg, jobNm); err != nil || !existed {
		t.Fatalf("DeleteJob = %v, %v", existed, err)
	}

	mustJob(t, m, in)

	if execs := executions(t, m); len(execs) != 0 {
		t.Fatalf("a job created again has executions: %+v", execs)
	}
}

func TestUpdateJobDropsOldTrigger(t *testing.T) {
	ctx := context.Background()

	for _, tc := range []struct {
		from, to containerapps.JobConfiguration
	}{
		{containerapps.JobConfiguration{}, scheduled("0 * * * *")},
		{scheduled("0 * * * *"), containerapps.JobConfiguration{TriggerType: containerapps.TriggerEvent}},
		{containerapps.JobConfiguration{TriggerType: containerapps.TriggerEvent}, containerapps.JobConfiguration{}},
	} {
		m := newMock()
		env := mustEnv(t, m)
		mustJob(t, m, jobInput(env.ARMID(), tc.from))

		job, err := m.UpdateJob(ctx, sub, rg, jobNm, func(cur containerapps.Job) (*containerapps.JobInput, error) {
			cfg := cur.Configuration
			cfg.TriggerType = tc.to.TriggerType

			if tc.to.ScheduleTriggerConfig != nil {
				cfg.ScheduleTriggerConfig = tc.to.ScheduleTriggerConfig
			}

			return jobInput(env.ARMID(), cfg), nil
		})
		if err != nil {
			t.Fatal(err)
		}

		c := job.Configuration
		if (c.ManualTriggerConfig != nil) != (c.TriggerType == containerapps.TriggerManual) ||
			(c.ScheduleTriggerConfig != nil) != (c.TriggerType == containerapps.TriggerSchedule) ||
			(c.EventTriggerConfig != nil) != (c.TriggerType == containerapps.TriggerEvent) {
			t.Errorf("%q to %q: configuration = %+v", tc.from.TriggerType, tc.to.TriggerType, c)
		}
	}
}

func TestUpdateJobKeepsTriggerSettings(t *testing.T) {
	m := newMock()
	env := mustEnv(t, m)
	three := int32(3)
	mustJob(t, m, jobInput(env.ARMID(), containerapps.JobConfiguration{
		ManualTriggerConfig: &containerapps.JobReplicas{Parallelism: &three},
	}))

	job, err := m.UpdateJob(context.Background(), sub, rg, jobNm,
		func(cur containerapps.Job) (*containerapps.JobInput, error) {
			cur.Configuration.TriggerType = "" // the default, Manual

			return jobInput(env.ARMID(), cur.Configuration), nil
		})
	if err != nil || *job.Configuration.ManualTriggerConfig.Parallelism != three {
		t.Fatalf("job = %+v, %v", job.Configuration.ManualTriggerConfig, err)
	}
}

func TestLocationCannotChange(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	env := mustEnv(t, m)
	job := jobInput(env.ARMID(), containerapps.JobConfiguration{})

	put := map[string]func(location string) (string, error){
		"environment": func(location string) (string, error) {
			got, _, err := m.CreateOrUpdateEnvironment(ctx, sub, rg, envNm, containerapps.EnvironmentInput{Location: location})

			return got.Location, err
		},
		"app": func(location string) (string, error) {
			got, _, err := m.CreateOrUpdateApp(ctx, sub, rg, appNm,
				&containerapps.AppInput{Location: location, EnvironmentID: env.ARMID()})

			return got.Location, err
		},
		"job": func(location string) (string, error) {
			job.Location = location
			got, _, err := m.CreateOrUpdateJob(ctx, sub, rg, jobNm, job)

			return got.Location, err
		},
	}

	for _, what := range []string{"environment", "app", "job"} {
		for _, same := range []string{region, "East US", ""} {
			if got, err := put[what](same); err != nil || got != region {
				t.Errorf("%s in %q = %q, %v", what, same, got, err)
			}
		}

		if _, err := put[what]("westus"); !errors.Is(err, containerapps.ErrLocationMismatch) || !cerrors.IsAlreadyExists(err) {
			t.Errorf("%s to westus: %v", what, err)
		}
	}

	if got, err := m.GetEnvironment(ctx, sub, rg, envNm); err != nil || got.Location != region {
		t.Errorf("environment after the refused move = %+v, %v", got, err)
	}
}

func TestExecutionHistoryIsBounded(t *testing.T) {
	m, clock := clockMock()
	env := mustEnv(t, m)
	mustJob(t, m, jobInput(env.ARMID(), scheduled("* * * * *")))
	clock.Advance(24*time.Hour - 10*time.Second)

	execs := executions(t, m)
	if len(execs) != 100 || !execs[0].StartTime.Equal(clock.Now().Truncate(time.Minute)) {
		t.Fatalf("%d executions, newest %v at %v", len(execs), execs[0].StartTime, clock.Now())
	}
}

func TestJobResultsAreCopies(t *testing.T) {
	m := newMock()
	env := mustEnv(t, m)
	in := jobInput(env.ARMID(), containerapps.JobConfiguration{Secrets: []containerapps.AppSecret{{Name: "s", Value: "v"}}})
	job := mustJob(t, m, in)

	in.Template.Containers[0].Command[0] = "changed"
	job.Configuration.Secrets[0].Value = "changed"
	*job.Configuration.ManualTriggerConfig.Parallelism = 9

	got, err := m.GetJob(context.Background(), sub, rg, jobNm)
	if err != nil || got.Template.Containers[0].Command[0] != "date" || got.Configuration.Secrets[0].Value != "v" ||
		*got.Configuration.ManualTriggerConfig.Parallelism != 1 {
		t.Fatalf("stored job changed through a copy: %+v, %v", got, err)
	}
}

func TestSnapshotKeepsJobs(t *testing.T) {
	m, clock := clockMock()
	ctx := context.Background()
	env := mustEnv(t, m)
	mustJob(t, m, jobInput(env.ARMID(), scheduled("*/15 * * * *")))
	clock.Advance(20 * time.Minute)

	before := executions(t, m)

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	restored := containerapps.New(&config.Options{Clock: clock})
	if err = restored.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	if after := executions(t, restored); len(after) != 1 || after[0].Name != before[0].Name {
		t.Fatalf("executions after restore = %+v, want %+v", after, before)
	}

	clock.Advance(15 * time.Minute)

	if n := len(executions(t, restored)); n != 2 {
		t.Fatalf("%d executions after the next slot", n)
	}
}

// A snapshot from before jobs, daprComponents and storages existed must clear
// the ones the mock holds.
func TestRestoreClearsWhatSnapshotLacks(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	env := mustEnv(t, m)

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	var old map[string]json.RawMessage
	if err = json.Unmarshal(data.State, &old); err != nil {
		t.Fatal(err)
	}

	for _, k := range []string{"apps", "daprComponents", "storages", "jobs", "executions"} {
		delete(old, k)
	}

	data.State, _ = json.Marshal(old)

	mustApp(t, m, &containerapps.AppInput{EnvironmentID: env.ARMID()})
	mustJob(t, m, jobInput(env.ARMID(), containerapps.JobConfiguration{}))

	if _, err = m.PutDaprComponent(ctx, sub, rg, envNm, &containerapps.DaprComponent{
		Name: "d", ComponentType: "state.redis", Version: "v1",
	}); err != nil {
		t.Fatal(err)
	}

	if err = m.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	dapr, _ := m.ListDaprComponents(ctx, sub, rg, envNm)
	apps, _ := m.ListAppsBySubscription(ctx, sub)
	jobs, _ := m.ListJobsBySubscription(ctx, sub)

	if len(dapr)+len(apps)+len(jobs) != 0 {
		t.Fatalf("left after restore: dapr %v, apps %v, jobs %v", dapr, apps, jobs)
	}
}

// A snapshot with one bad store must not replace or clear any of them.
func TestFailedRestoreKeepsState(t *testing.T) {
	ctx := context.Background()

	for _, kind := range []string{"environments", "apps", "daprComponents", "storages", "jobs", "executions"} {
		m, _ := clockMock()
		env := mustEnv(t, m)
		mustJob(t, m, jobInput(env.ARMID(), containerapps.JobConfiguration{}))

		if _, err := m.StartJob(ctx, sub, rg, jobNm, nil); err != nil {
			t.Fatal(err)
		}

		before, err := snapshottest.Take(ctx, m, snapshot.Options{})
		if err != nil {
			t.Fatal(err)
		}

		if err = m.Restore(ctx, snapshot.Segment{State: json.RawMessage(`{"` + kind + `":[]}`)}); err == nil {
			t.Fatalf("restore with a bad %s store succeeded", kind)
		}

		if after, err := snapshottest.Take(ctx, m, snapshot.Options{}); err != nil || string(after.State) != string(before.State) {
			t.Errorf("bad %s store changed the state to %s, %v", kind, after.State, err)
		}
	}
}

func TestConcurrentJobs(t *testing.T) {
	m, clock := clockMock()
	ctx := context.Background()
	env := mustEnv(t, m)

	var wg sync.WaitGroup

	for w := range 8 {
		wg.Go(func() {
			name := fmt.Sprintf("job-%d", w%2)

			for range 20 {
				_, _, _ = m.CreateOrUpdateJob(ctx, sub, rg, name, jobInput(env.ARMID(), scheduled("* * * * *")))
				_, _ = m.StartJob(ctx, sub, rg, name, nil)
				clock.Advance(time.Minute)
				_, _ = m.ListJobExecutions(ctx, sub, rg, name)
				_, _ = m.StopJob(ctx, sub, rg, name)
				_, _ = m.DeleteEnvironment(ctx, sub, rg, envNm)
				_, _ = snapshottest.Take(ctx, m, snapshot.Options{})

				if w == 0 {
					_, _ = m.DeleteJob(ctx, sub, rg, name)
				}
			}
		})
	}

	wg.Wait()

	// Every job left still has its environment.
	jobs, _ := m.ListJobsBySubscription(ctx, sub)
	if _, err := m.GetEnvironment(ctx, sub, rg, envNm); err != nil && len(jobs) > 0 {
		t.Fatalf("%d jobs without their environment", len(jobs))
	}
}
