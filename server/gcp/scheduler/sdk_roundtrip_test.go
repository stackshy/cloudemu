package scheduler_test

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sched "google.golang.org/api/cloudscheduler/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const testParent = "projects/demo/locations/us-central1"

func newSchedulerService(t *testing.T) *sched.Service {
	t.Helper()

	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	srv := gcpserver.New(gcpserver.Drivers{Scheduler: cloud.Scheduler})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	svc, err := sched.NewService(context.Background(),
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("cloudscheduler.NewService: %v", err)
	}

	return svc
}

func b64(s string) string {
	return base64.StdEncoding.EncodeToString([]byte(s))
}

func TestSDKHTTPTargetLifecycle(t *testing.T) {
	svc := newSchedulerService(t)
	ctx := context.Background()

	created, err := svc.Projects.Locations.Jobs.Create(testParent, &sched.Job{
		Name:     testParent + "/jobs/nightly",
		Schedule: "*/5 * * * *",
		TimeZone: "America/New_York",
		HttpTarget: &sched.HttpTarget{
			Uri:        "https://example.com/hook",
			HttpMethod: "POST",
			Body:       b64("hello"),
			Headers:    map[string]string{"X-Test": "1"},
		},
		RetryConfig: &sched.RetryConfig{RetryCount: 3},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	wantName := testParent + "/jobs/nightly"
	if created.Name != wantName {
		t.Fatalf("name = %q, want %q", created.Name, wantName)
	}

	// Defaults-on-create: state ENABLED, retry + attemptDeadline defaults.
	if created.State != "ENABLED" {
		t.Fatalf("state = %q, want ENABLED", created.State)
	}

	if created.AttemptDeadline != "180s" {
		t.Fatalf("attemptDeadline = %q, want 180s", created.AttemptDeadline)
	}

	if created.RetryConfig.MinBackoffDuration != "5s" || created.RetryConfig.MaxBackoffDuration != "3600s" ||
		created.RetryConfig.MaxDoublings != 5 {
		t.Fatalf("retry defaults not filled: %+v", created.RetryConfig)
	}

	got, err := svc.Projects.Locations.Jobs.Get(wantName).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	// Full round-trip of schedule / timeZone / target / retry / state.
	if got.Schedule != "*/5 * * * *" || got.TimeZone != "America/New_York" {
		t.Fatalf("schedule/tz round-trip: %q %q", got.Schedule, got.TimeZone)
	}

	if got.HttpTarget.Uri != "https://example.com/hook" || got.HttpTarget.HttpMethod != "POST" {
		t.Fatalf("httpTarget round-trip: %+v", got.HttpTarget)
	}

	if got.HttpTarget.Body != b64("hello") {
		t.Fatalf("body base64 = %q, want %q", got.HttpTarget.Body, b64("hello"))
	}

	if got.HttpTarget.Headers["X-Test"] != "1" {
		t.Fatalf("headers = %v", got.HttpTarget.Headers)
	}

	if got.RetryConfig.RetryCount != 3 {
		t.Fatalf("retryCount = %d, want 3", got.RetryConfig.RetryCount)
	}
}

func TestSDKPatchUpdateMask(t *testing.T) {
	svc := newSchedulerService(t)
	ctx := context.Background()
	name := testParent + "/jobs/patchme"

	_, err := svc.Projects.Locations.Jobs.Create(testParent, &sched.Job{
		Name:        name,
		Schedule:    "0 * * * *",
		HttpTarget:  &sched.HttpTarget{Uri: "https://a.example/x", HttpMethod: "POST"},
		RetryConfig: &sched.RetryConfig{RetryCount: 1},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// Patch schedule + body + retryCount, masked. httpTarget.uri is NOT in the
	// mask, so it must survive the retarget.
	patched, err := svc.Projects.Locations.Jobs.Patch(name, &sched.Job{
		Schedule:    "30 2 * * *",
		HttpTarget:  &sched.HttpTarget{Uri: "https://a.example/x", HttpMethod: "POST", Body: b64("v2")},
		RetryConfig: &sched.RetryConfig{RetryCount: 9},
	}).UpdateMask("schedule,httpTarget,retryConfig").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Patch: %v", err)
	}

	if patched.Schedule != "30 2 * * *" {
		t.Fatalf("schedule = %q, want 30 2 * * *", patched.Schedule)
	}

	if patched.HttpTarget.Body != b64("v2") {
		t.Fatalf("body = %q, want %q", patched.HttpTarget.Body, b64("v2"))
	}

	if patched.RetryConfig.RetryCount != 9 {
		t.Fatalf("retryCount = %d, want 9", patched.RetryConfig.RetryCount)
	}

	// A masked-out field (description) is untouched.
	if patched.Description != "" {
		t.Fatalf("description = %q, want empty", patched.Description)
	}
}

func TestSDKPauseResumeRun(t *testing.T) {
	svc := newSchedulerService(t)
	ctx := context.Background()
	name := testParent + "/jobs/togglable"

	if _, err := svc.Projects.Locations.Jobs.Create(testParent, &sched.Job{
		Name:       name,
		Schedule:   "* * * * *",
		HttpTarget: &sched.HttpTarget{Uri: "https://x.example/y"},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	paused, err := svc.Projects.Locations.Jobs.Pause(name, &sched.PauseJobRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Pause: %v", err)
	}

	if paused.State != "PAUSED" {
		t.Fatalf("state after pause = %q, want PAUSED", paused.State)
	}

	resumed, err := svc.Projects.Locations.Jobs.Resume(name, &sched.ResumeJobRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}

	if resumed.State != "ENABLED" {
		t.Fatalf("state after resume = %q, want ENABLED", resumed.State)
	}

	if _, err := svc.Projects.Locations.Jobs.Run(name, &sched.RunJobRequest{}).Context(ctx).Do(); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestSDKPubsubTargetAndList(t *testing.T) {
	svc := newSchedulerService(t)
	ctx := context.Background()

	if _, err := svc.Projects.Locations.Jobs.Create(testParent, &sched.Job{
		Name:     testParent + "/jobs/pub",
		Schedule: "0 0 * * *",
		PubsubTarget: &sched.PubsubTarget{
			TopicName:  "projects/demo/topics/events",
			Data:       b64("payload"),
			Attributes: map[string]string{"k": "v"},
		},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Create pubsub: %v", err)
	}

	got, err := svc.Projects.Locations.Jobs.Get(testParent + "/jobs/pub").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.PubsubTarget == nil || got.PubsubTarget.TopicName != "projects/demo/topics/events" {
		t.Fatalf("pubsubTarget round-trip: %+v", got.PubsubTarget)
	}

	if got.PubsubTarget.Data != b64("payload") || got.PubsubTarget.Attributes["k"] != "v" {
		t.Fatalf("pubsub data/attrs round-trip: %+v", got.PubsubTarget)
	}

	list, err := svc.Projects.Locations.Jobs.List(testParent).Context(ctx).Do()
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	if len(list.Jobs) != 1 || list.Jobs[0].Name != testParent+"/jobs/pub" {
		t.Fatalf("list = %d jobs, want 1 (pub)", len(list.Jobs))
	}
}

func TestSDKDeleteThenGet404(t *testing.T) {
	svc := newSchedulerService(t)
	ctx := context.Background()
	name := testParent + "/jobs/ephemeral"

	if _, err := svc.Projects.Locations.Jobs.Create(testParent, &sched.Job{
		Name:       name,
		Schedule:   "* * * * *",
		HttpTarget: &sched.HttpTarget{Uri: "https://z.example"},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	if _, err := svc.Projects.Locations.Jobs.Delete(name).Context(ctx).Do(); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	_, err := svc.Projects.Locations.Jobs.Get(name).Context(ctx).Do()
	assertGoogleErr(t, err, 404)
}

func TestSDKDuplicateCreate409(t *testing.T) {
	svc := newSchedulerService(t)
	ctx := context.Background()

	mk := func() error {
		_, err := svc.Projects.Locations.Jobs.Create(testParent, &sched.Job{
			Name:       testParent + "/jobs/dup",
			Schedule:   "* * * * *",
			HttpTarget: &sched.HttpTarget{Uri: "https://dup.example"},
		}).Context(ctx).Do()

		return err
	}

	if err := mk(); err != nil {
		t.Fatalf("first Create: %v", err)
	}

	assertGoogleErr(t, mk(), 409)
}

func TestSDKMissingTarget400(t *testing.T) {
	svc := newSchedulerService(t)
	ctx := context.Background()

	_, err := svc.Projects.Locations.Jobs.Create(testParent, &sched.Job{
		Name:     testParent + "/jobs/notarget",
		Schedule: "* * * * *",
	}).Context(ctx).Do()
	assertGoogleErr(t, err, 400)
}

func assertGoogleErr(t *testing.T, err error, wantCode int) {
	t.Helper()

	if err == nil {
		t.Fatalf("expected error with code %d, got nil", wantCode)
	}

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) {
		t.Fatalf("error %v is not a *googleapi.Error", err)
	}

	if gerr.Code != wantCode {
		t.Fatalf("error code = %d, want %d", gerr.Code, wantCode)
	}
}

// createSDKJob creates job under testParent and fails the test on an error.
func createSDKJob(t *testing.T, svc *sched.Service, job *sched.Job) *sched.Job {
	t.Helper()

	created, err := svc.Projects.Locations.Jobs.Create(testParent, job).Do()
	if err != nil {
		t.Fatalf("Create %s: %v", job.Name, err)
	}

	return created
}

// TestSDKPatchNestedMaskKeepsSiblings sends the update gcloud sends for
// "jobs update http --uri --max-retry-attempts": the body carries gcloud's own
// defaults for the fields the mask does not name, and those must be ignored.
func TestSDKPatchNestedMaskKeepsSiblings(t *testing.T) {
	svc := newSchedulerService(t)
	name := testParent + "/jobs/nested"

	createSDKJob(t, svc, &sched.Job{
		Name:     name,
		Schedule: "*/5 * * * *",
		HttpTarget: &sched.HttpTarget{
			Uri: "https://example.com/hook", HttpMethod: "PUT", Body: b64("keep-me"),
			Headers: map[string]string{"X-Keep": "1"},
		},
		RetryConfig: &sched.RetryConfig{
			RetryCount: 4, MinBackoffDuration: "10s", MaxBackoffDuration: "600s", MaxRetryDuration: "300s", MaxDoublings: 2,
		},
	})

	got, err := svc.Projects.Locations.Jobs.Patch(name, &sched.Job{
		HttpTarget: &sched.HttpTarget{Uri: "https://example.com/new", HttpMethod: "POST"},
		RetryConfig: &sched.RetryConfig{
			RetryCount: 1, MinBackoffDuration: "5s", MaxBackoffDuration: "3600s", MaxDoublings: 5,
		},
	}).UpdateMask("httpTarget.uri,retryConfig.retryCount").Do()
	if err != nil {
		t.Fatalf("Patch: %v", err)
	}

	if h := got.HttpTarget; h.Uri != "https://example.com/new" || h.HttpMethod != "PUT" || h.Body != b64("keep-me") || h.Headers["X-Keep"] != "1" {
		t.Errorf("httpTarget = %+v, want only uri changed", h)
	}

	if r := got.RetryConfig; r.RetryCount != 1 || r.MinBackoffDuration != "10s" || r.MaxBackoffDuration != "600s" ||
		r.MaxRetryDuration != "300s" || r.MaxDoublings != 2 {
		t.Errorf("retryConfig = %+v, want only retryCount changed", r)
	}
}

// TestSDKPatchUnknownMask400: a mask path the Job does not have (including
// malformed underscore paths) is refused, names the path, and leaves the job
// unchanged.
func TestSDKPatchUnknownMask400(t *testing.T) {
	svc := newSchedulerService(t)
	name := testParent + "/jobs/badmask"

	createSDKJob(t, svc, &sched.Job{Name: name, Schedule: "0 * * * *", HttpTarget: &sched.HttpTarget{Uri: "https://e.example"}})

	for _, path := range []string{"noSuchField", "description_", "description__", "_description", "http_target_.uri", "http_target.http__method"} {
		_, err := svc.Projects.Locations.Jobs.Patch(name, &sched.Job{
			Description: "x",
			HttpTarget:  &sched.HttpTarget{Uri: "https://new.example", HttpMethod: "PUT"},
		}).UpdateMask(path).Do()
		assertGoogleErr(t, err, 400)

		if !strings.Contains(err.Error(), path) {
			t.Errorf("mask %q: error %v does not name the path", path, err)
		}

		got, err := svc.Projects.Locations.Jobs.Get(name).Do()
		if err != nil {
			t.Fatalf("Get after rejected mask %q: %v", path, err)
		}

		if got.Description != "" || got.HttpTarget.Uri != "https://e.example" || got.HttpTarget.HttpMethod != "POST" {
			t.Errorf("mask %q changed stored job: %+v %+v", path, got, got.HttpTarget)
		}
	}
}

// TestSDKSystemHeaders verifies case-insensitive system header handling over
// the real SDK: HTTP targets always return Google-Cloud-Scheduler as User-Agent
// and default Content-Type only when none is set in any letter case.
func TestSDKSystemHeaders(t *testing.T) {
	svc := newSchedulerService(t)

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
		created := createSDKJob(t, svc, &sched.Job{
			Name:     fmt.Sprintf("%s/jobs/hdr-%d", testParent, i),
			Schedule: "0 * * * *",
			HttpTarget: &sched.HttpTarget{
				Uri: "https://e.example", HttpMethod: "POST", Body: b64("{}"), Headers: tc.in,
			},
		})
		if !maps.Equal(created.HttpTarget.Headers, tc.want) {
			t.Errorf("create headers %v = %v, want %v", tc.in, created.HttpTarget.Headers, tc.want)
		}

		got, err := svc.Projects.Locations.Jobs.Get(created.Name).Do()
		if err != nil {
			t.Fatalf("Get %s: %v", created.Name, err)
		}

		if !maps.Equal(got.HttpTarget.Headers, tc.want) {
			t.Errorf("get headers %v = %v, want %v", tc.in, got.HttpTarget.Headers, tc.want)
		}
	}

	ae := createSDKJob(t, svc, &sched.Job{
		Name:     testParent + "/jobs/hdr-ae",
		Schedule: "0 * * * *",
		AppEngineHttpTarget: &sched.AppEngineHttpTarget{
			RelativeUri: "/", Headers: map[string]string{"user-agent": "MyUA/1.0"},
		},
	})
	if want := map[string]string{"user-agent": "MyUA/1.0"}; !maps.Equal(ae.AppEngineHttpTarget.Headers, want) {
		t.Errorf("App Engine headers = %v, want %v", ae.AppEngineHttpTarget.Headers, want)
	}
}

// TestSDKPatchTargetCountRejected checks that a masked patch leaving zero or
// two targets returns 400 and leaves the stored job unchanged.
func TestSDKPatchTargetCountRejected(t *testing.T) {
	svc := newSchedulerService(t)
	name := testParent + "/jobs/oneof-sdk"

	createSDKJob(t, svc, &sched.Job{
		Name:         name,
		Schedule:     "0 * * * *",
		PubsubTarget: &sched.PubsubTarget{TopicName: "projects/demo/topics/events"},
	})

	for _, tc := range []struct {
		name string
		job  *sched.Job
		mask string
	}{
		{"add second target", &sched.Job{HttpTarget: &sched.HttpTarget{Uri: "https://b.example"}}, "httpTarget.uri"},
		{"clear only target", &sched.Job{}, "pubsubTarget"},
	} {
		_, err := svc.Projects.Locations.Jobs.Patch(name, tc.job).UpdateMask(tc.mask).Do()
		assertGoogleErr(t, err, 400)

		got, err := svc.Projects.Locations.Jobs.Get(name).Do()
		if err != nil {
			t.Fatalf("Get after %s: %v", tc.name, err)
		}

		if got.PubsubTarget == nil || got.PubsubTarget.TopicName != "projects/demo/topics/events" ||
			got.HttpTarget != nil || got.AppEngineHttpTarget != nil {
			t.Fatalf("stored job changed by rejected patch (%s): %+v", tc.name, got)
		}
	}
}

// TestSDKBodyRequiresCompatibleMethod checks body/method validation on create
// and patch via the real SDK, confirming a rejected patch leaves the job intact.
func TestSDKBodyRequiresCompatibleMethod(t *testing.T) {
	svc := newSchedulerService(t)

	_, err := svc.Projects.Locations.Jobs.Create(testParent, &sched.Job{
		Name:       testParent + "/jobs/bad-http-body",
		Schedule:   "0 * * * *",
		HttpTarget: &sched.HttpTarget{Uri: "https://e.example", HttpMethod: "GET", Body: b64("b")},
	}).Do()
	assertGoogleErr(t, err, 400)

	_, err = svc.Projects.Locations.Jobs.Create(testParent, &sched.Job{
		Name:                testParent + "/jobs/bad-ae-body",
		Schedule:            "0 * * * *",
		AppEngineHttpTarget: &sched.AppEngineHttpTarget{RelativeUri: "/", HttpMethod: "PATCH", Body: b64("b")},
	}).Do()
	assertGoogleErr(t, err, 400)

	name := testParent + "/jobs/body-patch-sdk"
	createSDKJob(t, svc, &sched.Job{
		Name:       name,
		Schedule:   "0 * * * *",
		HttpTarget: &sched.HttpTarget{Uri: "https://e.example", HttpMethod: "POST", Body: b64("keep")},
	})

	_, err = svc.Projects.Locations.Jobs.Patch(name, &sched.Job{
		HttpTarget: &sched.HttpTarget{HttpMethod: "GET"},
	}).UpdateMask("httpTarget.httpMethod").Do()
	assertGoogleErr(t, err, 400)

	got, err := svc.Projects.Locations.Jobs.Get(name).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.HttpTarget.HttpMethod != "POST" || got.HttpTarget.Body != b64("keep") {
		t.Fatalf("stored job changed by rejected patch: %+v", got.HttpTarget)
	}
}

// TestSDKPatchAppEngineRoutingHostIgnored checks that masking the output-only
// appEngineHttpTarget.appEngineRouting.host is a no-op via the real SDK.
func TestSDKPatchAppEngineRoutingHostIgnored(t *testing.T) {
	svc := newSchedulerService(t)
	evilPatch := &sched.Job{
		AppEngineHttpTarget: &sched.AppEngineHttpTarget{
			AppEngineRouting: &sched.AppEngineRouting{Host: "evil.example"},
		},
	}

	aeName := testParent + "/jobs/ae-host-sdk"
	createSDKJob(t, svc, &sched.Job{
		Name:     aeName,
		Schedule: "0 * * * *",
		AppEngineHttpTarget: &sched.AppEngineHttpTarget{
			RelativeUri:      "/",
			AppEngineRouting: &sched.AppEngineRouting{Service: "web"},
		},
	})

	if _, err := svc.Projects.Locations.Jobs.Patch(aeName, evilPatch).UpdateMask("appEngineHttpTarget.appEngineRouting.host").Do(); err != nil {
		t.Fatalf("Patch host with routing: %v", err)
	}

	got, err := svc.Projects.Locations.Jobs.Get(aeName).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.AppEngineHttpTarget.AppEngineRouting == nil || got.AppEngineHttpTarget.AppEngineRouting.Host != "" ||
		got.AppEngineHttpTarget.AppEngineRouting.Service != "web" {
		t.Fatalf("routing after host patch = %+v, want service web and empty host", got.AppEngineHttpTarget.AppEngineRouting)
	}

	nilName := testParent + "/jobs/ae-nil-host-sdk"
	createSDKJob(t, svc, &sched.Job{
		Name:                nilName,
		Schedule:            "0 * * * *",
		AppEngineHttpTarget: &sched.AppEngineHttpTarget{RelativeUri: "/"},
	})

	if _, err := svc.Projects.Locations.Jobs.Patch(nilName, evilPatch).UpdateMask("app_engine_http_target.app_engine_routing.host").Do(); err != nil {
		t.Fatalf("Patch host without routing: %v", err)
	}

	got, err = svc.Projects.Locations.Jobs.Get(nilName).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.AppEngineHttpTarget.AppEngineRouting != nil {
		t.Fatalf("routing allocated by output-only host patch: %+v", got.AppEngineHttpTarget.AppEngineRouting)
	}

	pubName := testParent + "/jobs/pub-host-sdk"
	createSDKJob(t, svc, &sched.Job{
		Name:         pubName,
		Schedule:     "0 * * * *",
		PubsubTarget: &sched.PubsubTarget{TopicName: "projects/demo/topics/events"},
	})

	if _, err := svc.Projects.Locations.Jobs.Patch(pubName, evilPatch).UpdateMask("appEngineHttpTarget.appEngineRouting.host").Do(); err != nil {
		t.Fatalf("Patch host on pubsub job: %v", err)
	}

	got, err = svc.Projects.Locations.Jobs.Get(pubName).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.AppEngineHttpTarget != nil || got.PubsubTarget == nil {
		t.Fatalf("pubsub job changed by output-only host patch: %+v", got)
	}
}

// TestSDKPauseTwice400: Cloud Scheduler reports FAILED_PRECONDITION as HTTP 400.
func TestSDKPauseTwice400(t *testing.T) {
	svc := newSchedulerService(t)
	name := testParent + "/jobs/twice"

	createSDKJob(t, svc, &sched.Job{Name: name, Schedule: "0 * * * *", HttpTarget: &sched.HttpTarget{Uri: "https://e.example"}})

	if _, err := svc.Projects.Locations.Jobs.Pause(name, &sched.PauseJobRequest{}).Do(); err != nil {
		t.Fatalf("Pause: %v", err)
	}

	_, err := svc.Projects.Locations.Jobs.Pause(name, &sched.PauseJobRequest{}).Do()
	assertGoogleErr(t, err, 400)

	var gerr *googleapi.Error
	if errors.As(err, &gerr); !strings.Contains(gerr.Body, `"FAILED_PRECONDITION"`) {
		t.Errorf("body = %s, want status FAILED_PRECONDITION", gerr.Body)
	}
}

// TestHTTPMethodEnumForms posts raw JSON, because the SDK can only send a name.
// proto3 JSON takes an enum as its name or its integer value.
func TestHTTPMethodEnumForms(t *testing.T) {
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Scheduler: cloudemu.NewGCP().Scheduler}))
	t.Cleanup(ts.Close)

	for i, tc := range []struct{ value, want string }{
		{`2`, `"httpMethod":"GET"`},
		{`"GET"`, `"httpMethod":"GET"`},
		{`0`, `"httpMethod":"POST"`},
		{`"HTTP_METHOD_UNSPECIFIED"`, `"httpMethod":"POST"`},
		{`2.5`, `invalid httpTarget.httpMethod`},
		{`"get"`, `invalid httpTarget.httpMethod`},
		{`99`, `invalid httpTarget.httpMethod`},
		{`-1`, `invalid httpTarget.httpMethod`},
	} {
		body := fmt.Sprintf(`{"name":"%s/jobs/m%d","schedule":"0 * * * *","httpTarget":{"uri":"https://e.example","httpMethod":%s}}`,
			testParent, i, tc.value)

		resp, err := http.Post(ts.URL+"/v1/"+testParent+"/jobs", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}

		raw, err := io.ReadAll(resp.Body)
		resp.Body.Close()

		if err != nil {
			t.Fatal(err)
		}

		wantStatus := http.StatusOK
		if strings.HasPrefix(tc.want, "invalid") {
			wantStatus = http.StatusBadRequest
		}

		if resp.StatusCode != wantStatus || !strings.Contains(string(raw), tc.want) {
			t.Errorf("httpMethod %s: %d %s, want %d with %s", tc.value, resp.StatusCode, raw, wantStatus, tc.want)
		}
	}
}
