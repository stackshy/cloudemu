package scheduler_test

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/providers/gcp/scheduler"
	"github.com/stackshy/cloudemu/v2/services/scheduler/driver"
)

const parent = "projects/demo/locations/us-central1"

func newMock() *scheduler.Mock {
	return scheduler.New(config.NewOptions())
}

func httpCfg(name string) driver.JobConfig {
	return driver.JobConfig{
		Name:       name,
		Schedule:   "* * * * *",
		HTTPTarget: &driver.HTTPTarget{URI: "https://e.example", HTTPMethod: "POST"},
	}
}

func TestCreateDefaults(t *testing.T) {
	m := newMock()

	job, err := m.CreateJob(context.Background(), httpCfg(parent+"/jobs/a"))
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	if job.State != driver.StateEnabled {
		t.Fatalf("state = %q, want ENABLED", job.State)
	}

	if job.AttemptDeadline != "180s" {
		t.Fatalf("attemptDeadline = %q, want 180s", job.AttemptDeadline)
	}

	// A job with no configured retry policy carries no retryConfig, so clients
	// don't see a default block they want to remove.
	if job.RetryConfig != nil {
		t.Fatalf("retryConfig = %+v, want nil for an unconfigured policy", job.RetryConfig)
	}

	// System headers are injected so the headers map is always present.
	if job.HTTPTarget.Headers[headerUserAgentKey] != "Google-Cloud-Scheduler" {
		t.Fatalf("User-Agent header = %q, want Google-Cloud-Scheduler", job.HTTPTarget.Headers[headerUserAgentKey])
	}
}

const headerUserAgentKey = "User-Agent"

// TestRetryConfigSubDefaults confirms a partially-set retry policy (only
// retryCount) has its computed sub-fields filled.
func TestRetryConfigSubDefaults(t *testing.T) {
	m := newMock()

	cfg := httpCfg(parent + "/jobs/rc")
	cfg.RetryConfig = &driver.RetryConfig{RetryCount: 4}

	job, err := m.CreateJob(context.Background(), cfg)
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	rc := job.RetryConfig
	if rc == nil || rc.RetryCount != 4 || rc.MinBackoffDuration != "5s" ||
		rc.MaxBackoffDuration != "3600s" || rc.MaxDoublings != 5 {
		t.Fatalf("retry sub-defaults not filled: %+v", rc)
	}
}

func TestCreateDuplicate(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	if _, err := m.CreateJob(ctx, httpCfg(parent+"/jobs/dup")); err != nil {
		t.Fatalf("first CreateJob: %v", err)
	}

	_, err := m.CreateJob(ctx, httpCfg(parent+"/jobs/dup"))
	if !cerrors.IsAlreadyExists(err) {
		t.Fatalf("second CreateJob err = %v, want AlreadyExists", err)
	}
}

func TestGetNotFound(t *testing.T) {
	m := newMock()

	_, err := m.GetJob(context.Background(), parent+"/jobs/nope")
	if !cerrors.IsNotFound(err) {
		t.Fatalf("GetJob err = %v, want NotFound", err)
	}
}

func TestListScopedToParent(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	_, _ = m.CreateJob(ctx, httpCfg(parent+"/jobs/b"))
	_, _ = m.CreateJob(ctx, httpCfg(parent+"/jobs/a"))
	_, _ = m.CreateJob(ctx, httpCfg("projects/demo/locations/europe-west1/jobs/z"))

	jobs, err := m.ListJobs(ctx, parent)
	if err != nil {
		t.Fatalf("ListJobs: %v", err)
	}

	if len(jobs) != 2 {
		t.Fatalf("len = %d, want 2 (scoped to %s)", len(jobs), parent)
	}

	// Deterministic name order.
	if jobs[0].Name != parent+"/jobs/a" || jobs[1].Name != parent+"/jobs/b" {
		t.Fatalf("order = %q, %q", jobs[0].Name, jobs[1].Name)
	}
}

func TestPatchMaskReplacesOnlyMaskedFields(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	name := parent + "/jobs/p"

	cfg := httpCfg(name)
	cfg.Description = "orig"
	cfg.RetryConfig = &driver.RetryConfig{RetryCount: 1}

	if _, err := m.CreateJob(ctx, cfg); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	patch := driver.JobConfig{
		Name:        name,
		Schedule:    "30 2 * * *",
		Description: "IGNORED",
		RetryConfig: &driver.RetryConfig{RetryCount: 7},
	}

	got, err := m.PatchJob(ctx, patch, []string{"schedule", "retryConfig"})
	if err != nil {
		t.Fatalf("PatchJob: %v", err)
	}

	if got.Schedule != "30 2 * * *" {
		t.Fatalf("schedule = %q, want patched", got.Schedule)
	}

	if got.RetryConfig.RetryCount != 7 {
		t.Fatalf("retryCount = %d, want 7", got.RetryConfig.RetryCount)
	}

	// description NOT in mask -> unchanged; httpTarget NOT in mask -> preserved.
	if got.Description != "orig" {
		t.Fatalf("description = %q, want orig (masked out)", got.Description)
	}

	if got.HTTPTarget == nil || got.HTTPTarget.URI != "https://e.example" {
		t.Fatalf("httpTarget lost on masked patch: %+v", got.HTTPTarget)
	}
}

func TestPauseResumeRun(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	name := parent + "/jobs/t"

	if _, err := m.CreateJob(ctx, httpCfg(name)); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	paused, err := m.PauseJob(ctx, name)
	if err != nil || paused.State != driver.StatePaused {
		t.Fatalf("PauseJob = %+v, %v", paused, err)
	}

	resumed, err := m.ResumeJob(ctx, name)
	if err != nil || resumed.State != driver.StateEnabled {
		t.Fatalf("ResumeJob = %+v, %v", resumed, err)
	}

	ran, err := m.RunJob(ctx, name)
	if err != nil {
		t.Fatalf("RunJob: %v", err)
	}

	if ran.LastAttemptTime.IsZero() {
		t.Fatalf("RunJob did not set LastAttemptTime")
	}
}

func TestDelete(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	name := parent + "/jobs/d"

	if _, err := m.CreateJob(ctx, httpCfg(name)); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	if err := m.DeleteJob(ctx, name); err != nil {
		t.Fatalf("DeleteJob: %v", err)
	}

	if err := m.DeleteJob(ctx, name); !cerrors.IsNotFound(err) {
		t.Fatalf("second DeleteJob err = %v, want NotFound", err)
	}
}

// TestCloneIsolation confirms the store hands out deep copies: mutating a
// returned job must not affect stored state.
func TestCloneIsolation(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	name := parent + "/jobs/iso"

	cfg := httpCfg(name)
	cfg.RetryConfig = &driver.RetryConfig{RetryCount: 2}

	job, err := m.CreateJob(ctx, cfg)
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	job.HTTPTarget.URI = "https://mutated"
	job.RetryConfig.RetryCount = 99

	got, err := m.GetJob(ctx, name)
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}

	if got.HTTPTarget.URI == "https://mutated" || got.RetryConfig.RetryCount == 99 {
		t.Fatalf("stored job mutated through returned pointer: %+v", got)
	}
}

// TestCreateRejectsInvalidSchedule: real Cloud Scheduler refuses an
// unparseable schedule or an unknown time zone with INVALID_ARGUMENT.
func TestCreateRejectsInvalidSchedule(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	for _, tc := range []struct{ schedule, tz string }{
		{"bogus", ""},
		{"61 * * * *", ""},
		{"0 9 * * *", "Not/AZone"},
	} {
		cfg := httpCfg(parent + "/jobs/bad")
		cfg.Schedule, cfg.TimeZone = tc.schedule, tc.tz

		_, err := m.CreateJob(ctx, cfg)
		if !cerrors.IsInvalidArgument(err) {
			t.Fatalf("CreateJob(%q, %q) err = %v, want InvalidArgument", tc.schedule, tc.tz, err)
		}

		if got := cerrors.Message(err); got != "Schedule or time zone is invalid." {
			t.Fatalf("message = %q", got)
		}
	}

	if _, err := m.GetJob(ctx, parent+"/jobs/bad"); !cerrors.IsNotFound(err) {
		t.Fatalf("rejected job was stored: %v", err)
	}
}

// TestPatchRejectsInvalidSchedule: a patch that would leave the job with an
// invalid schedule or time zone is refused and the job is left unchanged.
func TestPatchRejectsInvalidSchedule(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	name := parent + "/jobs/p"

	if _, err := m.CreateJob(ctx, httpCfg(name)); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	if _, err := m.PatchJob(ctx, driver.JobConfig{Name: name, Schedule: "bogus"}, []string{"schedule"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("PatchJob schedule err = %v, want InvalidArgument", err)
	}

	if _, err := m.PatchJob(ctx, driver.JobConfig{Name: name, TimeZone: "Nowhere"}, []string{"timeZone"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("PatchJob timeZone err = %v, want InvalidArgument", err)
	}

	got, err := m.GetJob(ctx, name)
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}

	if got.Schedule != "* * * * *" || got.TimeZone != "" {
		t.Fatalf("job changed by a rejected patch: schedule=%q tz=%q", got.Schedule, got.TimeZone)
	}
}

// TestScheduleTimeTracksClock: scheduleTime is the next run after "now" in the
// job's time zone, moves forward with the clock, and is absent while paused.
func TestScheduleTimeTracksClock(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 12, 16, 10, 7, 30, 0, time.UTC))
	m := scheduler.New(config.NewOptions(config.WithClock(clock)))
	ctx := context.Background()
	name := parent + "/jobs/daily"

	cfg := httpCfg(name)
	cfg.Schedule, cfg.TimeZone = "0 9 * * *", "America/New_York"

	created, err := m.CreateJob(ctx, cfg)
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	// 09:00 New York on 16 Dec is 14:00 UTC.
	if want := time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC); !created.ScheduleTime.Equal(want) {
		t.Fatalf("scheduleTime = %v, want %v", created.ScheduleTime, want)
	}

	clock.Advance(5 * time.Hour)

	got, err := m.GetJob(ctx, name)
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}

	if want := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC); !got.ScheduleTime.Equal(want) {
		t.Fatalf("scheduleTime after 5h = %v, want %v", got.ScheduleTime, want)
	}

	paused, err := m.PauseJob(ctx, name)
	if err != nil {
		t.Fatalf("PauseJob: %v", err)
	}

	if !paused.ScheduleTime.IsZero() {
		t.Fatalf("paused job scheduleTime = %v, want unset", paused.ScheduleTime)
	}
}

// TestRunJobRecordsStatus: a forced run records the attempt time and an OK
// status for the attempt.
func TestRunJobRecordsStatus(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	name := parent + "/jobs/r"

	created, err := m.CreateJob(ctx, httpCfg(name))
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	if created.Status != nil {
		t.Fatalf("status before any run = %+v, want nil", created.Status)
	}

	ran, err := m.RunJob(ctx, name)
	if err != nil {
		t.Fatalf("RunJob: %v", err)
	}

	if ran.Status == nil || ran.Status.Code != 0 || ran.LastAttemptTime.IsZero() {
		t.Fatalf("after run: status=%+v lastAttemptTime=%v, want OK status and an attempt time", ran.Status, ran.LastAttemptTime)
	}

	got, err := m.GetJob(ctx, name)
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}

	if got.Status == nil {
		t.Fatal("status not kept after run")
	}
}

// TestScheduleValidationEdgeCases covers the remaining create/patch paths:
// fields outside the update mask are not validated, a whole-resource replace
// (no mask) is, an empty schedule keeps being accepted, and a valid patch moves
// scheduleTime to the new schedule.
func TestScheduleValidationEdgeCases(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 12, 16, 10, 7, 30, 0, time.UTC))
	m := scheduler.New(config.NewOptions(config.WithClock(clock)))
	ctx := context.Background()
	name := parent + "/jobs/e"

	if _, err := m.CreateJob(ctx, httpCfg(name)); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	// The schedule in the body is ignored because the mask names only description.
	got, err := m.PatchJob(ctx, driver.JobConfig{Name: name, Description: "d", Schedule: "bogus"}, []string{"description"})
	if err != nil || got.Description != "d" || got.Schedule != "* * * * *" {
		t.Fatalf("PatchJob description = %+v, %v", got, err)
	}

	// No mask replaces the whole resource, so its schedule is validated.
	bad := httpCfg(name)
	bad.Schedule = "bogus"

	if _, err := m.PatchJob(ctx, bad, nil); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("PatchJob full replace err = %v, want InvalidArgument", err)
	}

	got, err = m.PatchJob(ctx, driver.JobConfig{Name: name, Schedule: "0 12 * * *"}, []string{"schedule"})
	if err != nil {
		t.Fatalf("PatchJob schedule: %v", err)
	}

	if want := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC); !got.ScheduleTime.Equal(want) {
		t.Fatalf("scheduleTime after patch = %v, want %v", got.ScheduleTime, want)
	}

	// An empty schedule was accepted before this change and still is; it has no
	// next run.
	empty := httpCfg(parent + "/jobs/empty")
	empty.Schedule = ""

	created, err := m.CreateJob(ctx, empty)
	if err != nil {
		t.Fatalf("CreateJob empty schedule: %v", err)
	}

	if !created.ScheduleTime.IsZero() {
		t.Fatalf("empty schedule scheduleTime = %v, want unset", created.ScheduleTime)
	}
}

// TestScheduleTimeOnListResumeAndRun covers scheduleTime on ListJobs, its
// return on resume, and a forced run of a paused job.
func TestScheduleTimeOnListResumeAndRun(t *testing.T) {
	m := scheduler.New(config.NewOptions(config.WithClock(config.NewFakeClock(time.Date(2026, 12, 16, 10, 7, 30, 0, time.UTC)))))
	ctx := context.Background()
	name := parent + "/jobs/l"

	if _, err := m.CreateJob(ctx, httpCfg(name)); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	list, err := m.ListJobs(ctx, parent)
	if err != nil || len(list) != 1 || list[0].ScheduleTime.IsZero() {
		t.Fatalf("ListJobs = %+v, %v; want one job with scheduleTime", list, err)
	}

	if _, err := m.PauseJob(ctx, name); err != nil {
		t.Fatalf("PauseJob: %v", err)
	}

	ran, err := m.RunJob(ctx, name)
	if err != nil || ran.Status == nil || !ran.ScheduleTime.IsZero() {
		t.Fatalf("RunJob on paused job = %+v, %v; want a status and no scheduleTime", ran, err)
	}

	resumed, err := m.ResumeJob(ctx, name)
	if err != nil || resumed.ScheduleTime.IsZero() {
		t.Fatalf("ResumeJob = %+v, %v; want scheduleTime back", resumed, err)
	}

	if _, err := m.RunJob(ctx, parent+"/jobs/missing"); !cerrors.IsNotFound(err) {
		t.Fatalf("RunJob missing err = %v, want NotFound", err)
	}
}

// TestReturnedStatusIsACopy: a caller mutating a returned job's Status must not
// change the stored job.
func TestReturnedStatusIsACopy(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	name := parent + "/jobs/c"

	if _, err := m.CreateJob(ctx, httpCfg(name)); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	ran, err := m.RunJob(ctx, name)
	if err != nil {
		t.Fatalf("RunJob: %v", err)
	}

	ran.Status.Code = 13

	got, err := m.GetJob(ctx, name)
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}

	if got.Status.Code != 0 {
		t.Fatalf("stored status changed through a returned copy: %+v", got.Status)
	}
}

// TestConcurrentRunAndRead exercises RunJob, GetJob, ListJobs and PatchJob from
// many goroutines; run with -race to check the new status and scheduleTime paths.
func TestConcurrentRunAndRead(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	name := parent + "/jobs/race"

	if _, err := m.CreateJob(ctx, httpCfg(name)); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	const workers = 8

	var wg sync.WaitGroup

	for i := 0; i < workers; i++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for j := 0; j < 50; j++ {
				_, _ = m.RunJob(ctx, name)
				_, _ = m.GetJob(ctx, name)
				_, _ = m.ListJobs(ctx, parent)
				_, _ = m.PatchJob(ctx, driver.JobConfig{Name: name, Schedule: "*/5 * * * *"}, []string{"schedule"})
			}
		}()
	}

	wg.Wait()

	got, err := m.GetJob(ctx, name)
	if err != nil || got.Status == nil || got.Schedule != "*/5 * * * *" {
		t.Fatalf("after concurrent calls: %+v, %v", got, err)
	}
}

// TestHugeIntervalRejectedWithoutHanging: an interval large enough to overflow
// is refused at create, and the service keeps answering afterwards.
func TestHugeIntervalRejectedWithoutHanging(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	cfg := httpCfg(parent + "/jobs/huge")
	cfg.Schedule = "every 4611686018427387904 hours"

	done := make(chan error, 1)

	go func() {
		_, err := m.CreateJob(ctx, cfg)
		done <- err
	}()

	select {
	case err := <-done:
		if !cerrors.IsInvalidArgument(err) {
			t.Fatalf("CreateJob err = %v, want InvalidArgument", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("CreateJob did not return: the next-run search hung")
	}

	if _, err := m.ListJobs(ctx, parent); err != nil {
		t.Fatalf("ListJobs after rejected create: %v", err)
	}
}

// TestPatchUnrelatedFieldOnLegacyInvalidSchedule: a job restored from a
// snapshot taken before validation existed can still have other fields
// patched; touching its schedule or time zone is validated.
func TestPatchUnrelatedFieldOnLegacyInvalidSchedule(t *testing.T) {
	ctx := context.Background()
	name := parent + "/jobs/legacy"

	snap := []byte(`{"jobs":{"` + name + `":{"Name":"` + name + `","Schedule":"bogus","State":"ENABLED",` +
		`"HTTPTarget":{"URI":"https://x.example","HTTPMethod":"POST"}}}}`)

	m := newMock()
	if err := m.Restore(ctx, snapshot.Segment{State: snap}); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	got, err := m.PatchJob(ctx, driver.JobConfig{Name: name, Description: "kept"}, []string{"description"})
	if err != nil || got.Description != "kept" {
		t.Fatalf("PatchJob description = %+v, %v; want success", got, err)
	}

	if !got.ScheduleTime.IsZero() {
		t.Fatalf("scheduleTime for an unparseable stored schedule = %v, want unset", got.ScheduleTime)
	}

	if _, err := m.PatchJob(ctx, driver.JobConfig{Name: name, TimeZone: "Etc/UTC"}, []string{"timeZone"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("PatchJob timeZone on invalid stored schedule err = %v, want InvalidArgument", err)
	}
}

// TestPatchUnrelatedFieldOnLegacyInvalidTarget: a job stored with a body its
// method forbids can still have other fields patched; touching its target is
// validated.
func TestPatchUnrelatedFieldOnLegacyInvalidTarget(t *testing.T) {
	ctx := context.Background()
	name := parent + "/jobs/legacy"

	snap := []byte(`{"jobs":{"` + name + `":{"Name":"` + name + `","Schedule":"0 * * * *","State":"ENABLED",` +
		`"HTTPTarget":{"URI":"https://x.example","HTTPMethod":"GET","Body":"aGk="}}}}`)

	m := newMock()
	if err := m.Restore(ctx, snapshot.Segment{State: snap}); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	got, err := m.PatchJob(ctx, driver.JobConfig{Name: name, Description: "kept"}, []string{"description"})
	if err != nil || got.Description != "kept" {
		t.Fatalf("PatchJob description = %+v, %v; want success", got, err)
	}

	cfg := driver.JobConfig{Name: name, HTTPTarget: &driver.HTTPTarget{URI: "https://y.example"}}
	if _, err := m.PatchJob(ctx, cfg, []string{"http_target.uri"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("PatchJob http_target.uri on a GET job with a body err = %v, want InvalidArgument", err)
	}
}

// patchOne creates base, patches it with cfg under mask and returns the result.
func patchOne(t *testing.T, base, cfg driver.JobConfig, mask ...string) *driver.Job {
	t.Helper()

	m := newMock()
	ctx := context.Background()
	base.Name, base.Schedule = parent+"/jobs/one", "0 * * * *"
	cfg.Name = base.Name

	if _, err := m.CreateJob(ctx, base); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	got, err := m.PatchJob(ctx, cfg, mask)
	if err != nil {
		t.Fatalf("PatchJob %v: %v", mask, err)
	}

	return got
}

// TestPatchNestedMask: a nested mask path changes that subfield only, for
// every message a job holds.
func TestPatchNestedMask(t *testing.T) {
	pubsub := driver.JobConfig{PubsubTarget: &driver.PubsubTarget{
		TopicName: "projects/p/topics/t", Data: []byte("d"), Attributes: map[string]string{"a": "1"},
	}}

	got := patchOne(t, pubsub, driver.JobConfig{PubsubTarget: &driver.PubsubTarget{Attributes: map[string]string{"b": "2"}}},
		"pubsubTarget.attributes").PubsubTarget
	if got.TopicName != "projects/p/topics/t" || string(got.Data) != "d" || len(got.Attributes) != 1 || got.Attributes["b"] != "2" {
		t.Errorf("pubsubTarget = %+v, want only attributes changed", got)
	}

	appEngine := driver.JobConfig{AppEngineHTTPTarget: &driver.AppEngineHTTPTarget{
		HTTPMethod: "PUT", RelativeURI: "/old", Headers: map[string]string{"X-Keep": "1"}, Body: []byte("b"),
		AppEngineRouting: &driver.AppEngineRouting{Service: "web", Version: "v1"},
	}}

	ae := patchOne(t, appEngine, driver.JobConfig{AppEngineHTTPTarget: &driver.AppEngineHTTPTarget{
		HTTPMethod: "POST", RelativeURI: "/new", AppEngineRouting: &driver.AppEngineRouting{Version: "v2"},
	}}, "appEngineHttpTarget.relativeUri", "app_engine_http_target.app_engine_routing.version").AppEngineHTTPTarget
	if ae.RelativeURI != "/new" || ae.HTTPMethod != "PUT" || ae.Headers["X-Keep"] != "1" || string(ae.Body) != "b" ||
		*ae.AppEngineRouting != (driver.AppEngineRouting{Service: "web", Version: "v2"}) {
		t.Errorf("appEngineHttpTarget = %+v routing %+v, want only relativeUri and version changed", ae, ae.AppEngineRouting)
	}
}

// TestPatchNestedMaskClears: a masked subfield missing from the body is
// cleared, back to its default where it has one.
func TestPatchNestedMaskClears(t *testing.T) {
	base := httpCfg("")
	base.HTTPTarget.HTTPMethod = "PUT"
	base.HTTPTarget.Body = []byte("b")
	base.RetryConfig = &driver.RetryConfig{RetryCount: 3, MinBackoffDuration: "10s"}

	got := patchOne(t, base, driver.JobConfig{}, "httpTarget.body", "httpTarget.httpMethod", "retryConfig.minBackoffDuration")
	if got.HTTPTarget.Body != nil || got.HTTPTarget.HTTPMethod != "POST" || got.HTTPTarget.URI != base.HTTPTarget.URI {
		t.Errorf("httpTarget = %+v, want body cleared, method POST, uri kept", got.HTTPTarget)
	}

	if got.RetryConfig.MinBackoffDuration != "5s" || got.RetryConfig.RetryCount != 3 {
		t.Errorf("retryConfig = %+v, want default minBackoffDuration and retryCount kept", got.RetryConfig)
	}

	// Clearing a subfield of a message the job does not have adds nothing.
	if got := patchOne(t, httpCfg(""), driver.JobConfig{}, "retryConfig.retryCount", "pubsubTarget.data"); got.RetryConfig != nil ||
		got.PubsubTarget != nil {
		t.Errorf("job gained %+v / %+v from cleared subfields", got.RetryConfig, got.PubsubTarget)
	}
}

// TestPatchAuthToken: oauthToken and oidcToken are one oneof, so setting one
// drops the other, and gcloud's --clear-auth-token (every subfield masked, none
// sent) leaves no token.
func TestPatchAuthToken(t *testing.T) {
	base := httpCfg("")
	base.HTTPTarget.OidcToken = &driver.OidcToken{ServiceAccountEmail: "a@x", Audience: "aud"}

	patch := driver.JobConfig{HTTPTarget: &driver.HTTPTarget{OAuthToken: &driver.OAuthToken{ServiceAccountEmail: "b@x"}}}

	got := patchOne(t, base, patch, "httpTarget.oauthToken.serviceAccountEmail").HTTPTarget
	if got.OidcToken != nil || got.OAuthToken == nil || got.OAuthToken.ServiceAccountEmail != "b@x" {
		t.Errorf("tokens = %+v / %+v, want only oauthToken", got.OAuthToken, got.OidcToken)
	}

	got = patchOne(t, base, driver.JobConfig{HTTPTarget: &driver.HTTPTarget{}},
		"httpTarget.oauthToken.scope", "httpTarget.oauthToken.serviceAccountEmail",
		"httpTarget.oidcToken.audience", "httpTarget.oidcToken.serviceAccountEmail").HTTPTarget
	if got.OidcToken != nil || got.OAuthToken != nil {
		t.Errorf("tokens = %+v / %+v, want none", got.OAuthToken, got.OidcToken)
	}
}

// TestPatchMaskPaths: a path the Job does not have is refused and changes
// nothing; output-only paths are ignored (AIP-203) and "*" replaces everything.
func TestPatchMaskPaths(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	cfg := httpCfg(parent + "/jobs/mask")

	if _, err := m.CreateJob(ctx, cfg); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	cfg.Description = "changed"

	for _, path := range []string{
		"noSuchField", "httpTarget.nope", "httpTarget.", "schedule.x", "retryConfig.nope", "pubsubTarget.nope",
		"appEngineHttpTarget.appEngineRouting.nope", "httpTarget.oidcToken.nope", "httpTarget.headers.X-Keep",
		"description_", "description__", "_description", "http_target_.uri", "http_target._uri",
		"http_target.http__method", "http_target..uri", "",
	} {
		_, err := m.PatchJob(ctx, cfg, []string{"description", path})
		if !cerrors.IsInvalidArgument(err) || !strings.Contains(cerrors.Message(err), path) {
			t.Errorf("mask %q: err = %v, want InvalidArgument naming the path", path, err)
		}
	}

	got, err := m.PatchJob(ctx, cfg, []string{"state", "userUpdateTime", "status.code", "name"})
	if err != nil || got.Description != "" {
		t.Fatalf("output-only mask = %+v, %v; want success and nothing changed", got, err)
	}

	got, err = m.PatchJob(ctx, cfg, []string{"*"})
	if err != nil || got.Description != "changed" {
		t.Fatalf("mask * = %+v, %v; want the job replaced", got, err)
	}
}

// TestPatchAppEngineRoutingHostIgnored: appEngineRouting.host is output-only,
// so masking it is a no-op and does not allocate nested messages.
func TestPatchAppEngineRoutingHostIgnored(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	patchHost := func(name string) driver.JobConfig {
		return driver.JobConfig{
			Name: name,
			AppEngineHTTPTarget: &driver.AppEngineHTTPTarget{
				AppEngineRouting: &driver.AppEngineRouting{Host: "evil.example"},
			},
		}
	}

	aeName := parent + "/jobs/ae-routing"
	if _, err := m.CreateJob(ctx, driver.JobConfig{
		Name: aeName, Schedule: "0 * * * *",
		AppEngineHTTPTarget: &driver.AppEngineHTTPTarget{
			RelativeURI:      "/",
			AppEngineRouting: &driver.AppEngineRouting{Service: "web"},
		},
	}); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	got, err := m.PatchJob(ctx, patchHost(aeName), []string{"appEngineHttpTarget.appEngineRouting.host"})
	if err != nil || got.AppEngineHTTPTarget.AppEngineRouting.Host != "" || got.AppEngineHTTPTarget.AppEngineRouting.Service != "web" {
		t.Fatalf("PatchJob host with routing = %+v, %v; want host empty and service web", got, err)
	}

	nilRoutingName := parent + "/jobs/ae-nil-routing"
	if _, err := m.CreateJob(ctx, driver.JobConfig{
		Name: nilRoutingName, Schedule: "0 * * * *",
		AppEngineHTTPTarget: &driver.AppEngineHTTPTarget{RelativeURI: "/"},
	}); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	got, err = m.PatchJob(ctx, patchHost(nilRoutingName), []string{"app_engine_http_target.app_engine_routing.host"})
	if err != nil || got.AppEngineHTTPTarget.AppEngineRouting != nil {
		t.Fatalf("PatchJob host without routing = %+v, %v; want routing nil", got, err)
	}

	pubName := parent + "/jobs/pub-routing"
	if _, err := m.CreateJob(ctx, driver.JobConfig{
		Name: pubName, Schedule: "0 * * * *",
		PubsubTarget: &driver.PubsubTarget{TopicName: "projects/p/topics/t"},
	}); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	got, err = m.PatchJob(ctx, patchHost(pubName), []string{"appEngineHttpTarget.appEngineRouting.host"})
	if err != nil || got.AppEngineHTTPTarget != nil || got.PubsubTarget == nil {
		t.Fatalf("PatchJob host on pubsub job = %+v, %v; want appEngineHttpTarget nil", got, err)
	}
}

// TestPauseRequiresEnabled: only an ENABLED job can be paused, and a change of
// state moves userUpdateTime. Resuming an ENABLED job keeps succeeding, because
// Terraform's google provider calls :resume after every create.
func TestPauseRequiresEnabled(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC))
	m := scheduler.New(config.NewOptions(config.WithClock(clock)))
	ctx := context.Background()
	name := parent + "/jobs/state"

	created, err := m.CreateJob(ctx, httpCfg(name))
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	clock.Advance(time.Minute)

	same, err := m.ResumeJob(ctx, name)
	if err != nil || same.State != driver.StateEnabled || !same.UserUpdateTime.Equal(created.UserUpdateTime) {
		t.Fatalf("ResumeJob on an ENABLED job = %+v, %v; want it unchanged", same, err)
	}

	paused, err := m.PauseJob(ctx, name)
	if err != nil || !paused.UserUpdateTime.Equal(clock.Now()) {
		t.Fatalf("PauseJob = %+v, %v; want userUpdateTime %v", paused, err, clock.Now())
	}

	clock.Advance(time.Minute)

	if _, err := m.PauseJob(ctx, name); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("second PauseJob err = %v, want FailedPrecondition", err)
	}

	resumed, err := m.ResumeJob(ctx, name)
	if err != nil || resumed.State != driver.StateEnabled || !resumed.UserUpdateTime.Equal(clock.Now()) {
		t.Fatalf("ResumeJob = %+v, %v; want ENABLED with userUpdateTime %v", resumed, err, clock.Now())
	}
}

// TestSystemHeadersIgnoreCase: header names are case-insensitive. Cloud
// Scheduler always sends its own User-Agent on an HTTP target, and defaults
// Content-Type only when the user set none.
func TestSystemHeadersIgnoreCase(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	for i, tc := range []struct{ in, want map[string]string }{
		{
			map[string]string{"user-agent": "MyUA/1.0", "content-type": "application/json", "X-A": "1"},
			map[string]string{"User-Agent": "Google-Cloud-Scheduler", "content-type": "application/json", "X-A": "1"},
		},
		{
			map[string]string{"User-Agent": ""},
			map[string]string{"User-Agent": "Google-Cloud-Scheduler", "Content-Type": "application/octet-stream"},
		},
	} {
		cfg := httpCfg(fmt.Sprintf("%s/jobs/h%d", parent, i))
		cfg.HTTPTarget.Headers, cfg.HTTPTarget.Body = tc.in, []byte("{}")

		job, err := m.CreateJob(ctx, cfg)
		if err != nil {
			t.Fatalf("CreateJob: %v", err)
		}

		if !maps.Equal(job.HTTPTarget.Headers, tc.want) {
			t.Errorf("headers %v stored as %v, want %v", tc.in, job.HTTPTarget.Headers, tc.want)
		}
	}

	// An App Engine target keeps the user's User-Agent, without a second one.
	ae, err := m.CreateJob(ctx, driver.JobConfig{
		Name: parent + "/jobs/ae", Schedule: "0 * * * *",
		AppEngineHTTPTarget: &driver.AppEngineHTTPTarget{RelativeURI: "/", Headers: map[string]string{"user-agent": "MyUA/1.0"}},
	})
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	if want := map[string]string{"user-agent": "MyUA/1.0"}; !maps.Equal(ae.AppEngineHTTPTarget.Headers, want) {
		t.Errorf("App Engine headers = %v, want %v", ae.AppEngineHTTPTarget.Headers, want)
	}
}

// TestUnknownHTTPMethodRejected: create and patch refuse a method that is no
// HttpMethod name, for both targets that have one, and an unset one is POST.
func TestUnknownHTTPMethodRejected(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	cfg := httpCfg(parent + "/jobs/method")
	cfg.HTTPTarget.HTTPMethod = ""

	job, err := m.CreateJob(ctx, cfg)
	if err != nil || job.HTTPTarget.HTTPMethod != "POST" {
		t.Fatalf("CreateJob without a method = %+v, %v; want POST", job, err)
	}

	for _, bad := range []driver.JobConfig{
		{HTTPTarget: &driver.HTTPTarget{URI: "https://e.example", HTTPMethod: "2.5"}},
		{AppEngineHTTPTarget: &driver.AppEngineHTTPTarget{HTTPMethod: "get"}},
	} {
		bad.Name = parent + "/jobs/bad"
		if _, err := m.CreateJob(ctx, bad); !cerrors.IsInvalidArgument(err) {
			t.Errorf("CreateJob err = %v, want InvalidArgument", err)
		}

		bad.Name = cfg.Name
		if _, err := m.PatchJob(ctx, bad, nil); !cerrors.IsInvalidArgument(err) {
			t.Errorf("PatchJob err = %v, want InvalidArgument", err)
		}
	}
}

// TestPatchKeepsExactlyOneTarget: a masked patch that would leave a job with
// zero or two targets is refused and leaves the stored job unchanged.
func TestPatchKeepsExactlyOneTarget(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	name := parent + "/jobs/oneof"

	base := driver.JobConfig{
		Name:         name,
		Schedule:     "0 * * * *",
		PubsubTarget: &driver.PubsubTarget{TopicName: "projects/p/topics/t"},
	}
	if _, err := m.CreateJob(ctx, base); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	// Adding a second target leaves two targets.
	two := driver.JobConfig{Name: name, HTTPTarget: &driver.HTTPTarget{URI: "https://b.example"}}
	if _, err := m.PatchJob(ctx, two, []string{"httpTarget.uri"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("PatchJob adding second target err = %v, want InvalidArgument", err)
	}

	// Clearing the only target leaves zero targets.
	if _, err := m.PatchJob(ctx, driver.JobConfig{Name: name}, []string{"pubsubTarget"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("PatchJob clearing only target err = %v, want InvalidArgument", err)
	}

	got, err := m.GetJob(ctx, name)
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}

	if got.PubsubTarget == nil || got.HTTPTarget != nil || got.AppEngineHTTPTarget != nil {
		t.Fatalf("stored job changed by refused patch: %+v", got)
	}

	// A missing field on an absent target keeps the existing target intact.
	kept, err := m.PatchJob(ctx, driver.JobConfig{Name: name}, []string{"httpTarget.uri"})
	if err != nil || kept.PubsubTarget == nil || kept.HTTPTarget != nil {
		t.Fatalf("PatchJob absent target field = %+v, %v; want pubsubTarget kept", kept, err)
	}

	// Switching targets by masking both the new and old target succeeds.
	switched, err := m.PatchJob(ctx, two, []string{"httpTarget", "pubsubTarget"})
	if err != nil || switched.HTTPTarget == nil || switched.PubsubTarget != nil {
		t.Fatalf("PatchJob switch target = %+v, %v; want only httpTarget", switched, err)
	}
}

// TestBodyRequiresCompatibleMethod: a request body is allowed only with POST,
// PUT or PATCH on an HTTP target, and POST or PUT on an App Engine target, on
// both create and the patched copy.
func TestBodyRequiresCompatibleMethod(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	for _, tc := range []struct {
		name string
		cfg  driver.JobConfig
		ok   bool
	}{
		{"http GET body", driver.JobConfig{HTTPTarget: &driver.HTTPTarget{URI: "https://e.example", HTTPMethod: "GET", Body: []byte("b")}}, false},
		{"http PATCH body", driver.JobConfig{HTTPTarget: &driver.HTTPTarget{URI: "https://e.example", HTTPMethod: "PATCH", Body: []byte("b")}}, true},
		{"app engine PATCH body", driver.JobConfig{AppEngineHTTPTarget: &driver.AppEngineHTTPTarget{RelativeURI: "/", HTTPMethod: "PATCH", Body: []byte("b")}}, false},
		{"app engine PUT body", driver.JobConfig{AppEngineHTTPTarget: &driver.AppEngineHTTPTarget{RelativeURI: "/", HTTPMethod: "PUT", Body: []byte("b")}}, true},
		{"app engine default POST body", driver.JobConfig{AppEngineHTTPTarget: &driver.AppEngineHTTPTarget{RelativeURI: "/", Body: []byte("b")}}, true},
	} {
		tc.cfg.Name = parent + "/jobs/" + strings.ReplaceAll(tc.name, " ", "-")
		tc.cfg.Schedule = "0 * * * *"

		_, err := m.CreateJob(ctx, tc.cfg)
		if tc.ok && err != nil {
			t.Errorf("%s: CreateJob = %v, want ok", tc.name, err)
		}

		if !tc.ok && !cerrors.IsInvalidArgument(err) {
			t.Errorf("%s: CreateJob = %v, want InvalidArgument", tc.name, err)
		}
	}

	// Patching httpTarget.httpMethod to GET on a POST job with a body must fail
	// and keep the stored job unchanged.
	name := parent + "/jobs/body-patch"
	base := httpCfg(name)
	base.HTTPTarget.Body = []byte("keep")

	if _, err := m.CreateJob(ctx, base); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	if _, err := m.PatchJob(ctx, driver.JobConfig{Name: name, HTTPTarget: &driver.HTTPTarget{HTTPMethod: "GET"}},
		[]string{"httpTarget.httpMethod"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("PatchJob GET keeping body = %v, want InvalidArgument", err)
	}

	got, err := m.GetJob(ctx, name)
	if err != nil || got.HTTPTarget.HTTPMethod != "POST" || string(got.HTTPTarget.Body) != "keep" {
		t.Fatalf("stored job after refused patch = %+v, %v", got, err)
	}

	// A masked-out incompatible body in the patch request is ignored.
	ignored := driver.JobConfig{
		Name: name, Description: "ok",
		HTTPTarget: &driver.HTTPTarget{HTTPMethod: "GET", Body: []byte("ignored")},
	}
	if got, err = m.PatchJob(ctx, ignored, []string{"description"}); err != nil || got.Description != "ok" {
		t.Fatalf("PatchJob description with ignored GET+body = %+v, %v", got, err)
	}

	// Changing to GET while clearing the body in the same mask succeeds.
	cleared, err := m.PatchJob(ctx, driver.JobConfig{Name: name, HTTPTarget: &driver.HTTPTarget{HTTPMethod: "GET"}},
		[]string{"httpTarget.httpMethod", "httpTarget.body"})
	if err != nil || cleared.HTTPTarget.HTTPMethod != "GET" || cleared.HTTPTarget.Body != nil {
		t.Fatalf("PatchJob GET clearing body = %+v, %v", cleared, err)
	}
}
