package scheduler_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sched "google.golang.org/api/cloudscheduler/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// newClockedSchedulerService serves Cloud Scheduler on a fake clock.
func newClockedSchedulerService(t *testing.T, now time.Time) *sched.Service {
	t.Helper()

	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"), config.WithClock(config.NewFakeClock(now)))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Scheduler: cloud.Scheduler}))
	t.Cleanup(ts.Close)

	svc, err := sched.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("cloudscheduler.NewService: %v", err)
	}

	return svc
}

// TestSDKInvalidSchedule400 drives the real client: an unparseable schedule or
// time zone is refused with 400 INVALID_ARGUMENT on create and on patch.
func TestSDKInvalidSchedule400(t *testing.T) {
	svc := newSchedulerService(t)
	ctx := context.Background()
	name := testParent + "/jobs/cron"

	_, err := svc.Projects.Locations.Jobs.Create(testParent, &sched.Job{
		Name:       name,
		Schedule:   "bogus",
		HttpTarget: &sched.HttpTarget{Uri: "https://x.example"},
	}).Context(ctx).Do()
	assertInvalidSchedule(t, err)

	if _, err := svc.Projects.Locations.Jobs.Create(testParent, &sched.Job{
		Name:       name,
		Schedule:   "0 9 * * 1-5",
		HttpTarget: &sched.HttpTarget{Uri: "https://x.example"},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Create valid: %v", err)
	}

	_, err = svc.Projects.Locations.Jobs.Patch(name, &sched.Job{TimeZone: "Not/AZone"}).
		UpdateMask("timeZone").Context(ctx).Do()
	assertInvalidSchedule(t, err)
}

// TestSDKScheduleTimeAndRunStatus: scheduleTime is populated on read, and a
// forced run reports its attempt time and an OK status.
func TestSDKScheduleTimeAndRunStatus(t *testing.T) {
	svc := newClockedSchedulerService(t, time.Date(2026, 12, 16, 10, 7, 30, 0, time.UTC))
	ctx := context.Background()
	name := testParent + "/jobs/hourly"

	created, err := svc.Projects.Locations.Jobs.Create(testParent, &sched.Job{
		Name:         name,
		Schedule:     "every 2 hours synchronized",
		PubsubTarget: &sched.PubsubTarget{TopicName: "projects/demo/topics/t", Data: b64("x")},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if created.ScheduleTime != "2026-12-16T12:00:00Z" {
		t.Fatalf("scheduleTime = %q, want 2026-12-16T12:00:00Z", created.ScheduleTime)
	}

	if created.Status != nil {
		t.Fatalf("status before any run = %+v, want absent", created.Status)
	}

	ran, err := svc.Projects.Locations.Jobs.Run(name, &sched.RunJobRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if ran.Status == nil || ran.Status.Code != 0 {
		t.Fatalf("status after run = %+v, want OK", ran.Status)
	}

	if ran.LastAttemptTime != "2026-12-16T10:07:30Z" {
		t.Fatalf("lastAttemptTime = %q", ran.LastAttemptTime)
	}

	paused, err := svc.Projects.Locations.Jobs.Pause(name, &sched.PauseJobRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Pause: %v", err)
	}

	if paused.ScheduleTime != "" {
		t.Fatalf("paused scheduleTime = %q, want absent", paused.ScheduleTime)
	}
}

func assertInvalidSchedule(t *testing.T, err error) {
	t.Helper()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != 400 {
		t.Fatalf("err = %v, want a 400 googleapi.Error", err)
	}

	if !strings.Contains(gerr.Message, "Schedule or time zone is invalid.") {
		t.Fatalf("message = %q", gerr.Message)
	}
}

// TestSDKListAndFullReplace: List carries scheduleTime, and a patch with no
// updateMask (a whole-resource replace) validates the schedule it would store.
func TestSDKListAndFullReplace(t *testing.T) {
	svc := newClockedSchedulerService(t, time.Date(2026, 12, 16, 10, 7, 30, 0, time.UTC))
	ctx := context.Background()
	name := testParent + "/jobs/listed"

	if _, err := svc.Projects.Locations.Jobs.Create(testParent, &sched.Job{
		Name:       name,
		Schedule:   "0 9 * * *",
		TimeZone:   "Etc/UTC",
		HttpTarget: &sched.HttpTarget{Uri: "https://x.example"},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	list, err := svc.Projects.Locations.Jobs.List(testParent).Context(ctx).Do()
	if err != nil || len(list.Jobs) != 1 || list.Jobs[0].ScheduleTime != "2026-12-17T09:00:00Z" {
		t.Fatalf("List = %+v, %v; want scheduleTime 2026-12-17T09:00:00Z", list, err)
	}

	_, err = svc.Projects.Locations.Jobs.Patch(name, &sched.Job{
		Schedule:   "bogus",
		HttpTarget: &sched.HttpTarget{Uri: "https://x.example"},
	}).Context(ctx).Do()
	assertInvalidSchedule(t, err)

	_, err = svc.Projects.Locations.Jobs.Run(testParent+"/jobs/missing", &sched.RunJobRequest{}).Context(ctx).Do()
	assertGoogleErr(t, err, 404)
}
