package cloudtasks_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	tasks "google.golang.org/api/cloudtasks/v2"
	"google.golang.org/api/googleapi"
)

func httpTask(name string) *tasks.Task {
	return &tasks.Task{
		Name:        name,
		HttpRequest: &tasks.HttpRequest{Url: "https://example.com/hook", HttpMethod: "POST", Body: "aGk="},
	}
}

func wantHTTPCode(t *testing.T, err error, code int) {
	t.Helper()

	var ge *googleapi.Error
	if !errors.As(err, &ge) || ge.Code != code {
		t.Fatalf("want HTTP %d, got %v", code, err)
	}
}

func TestSDKTaskLifecycle(t *testing.T) {
	svc := newTasksService(t)
	ctx := context.Background()
	queue := testParent + "/queues/jobs"

	if _, err := svc.Projects.Locations.Queues.Create(testParent, &tasks.Queue{Name: queue}).Context(ctx).Do(); err != nil {
		t.Fatalf("create queue: %v", err)
	}

	api := svc.Projects.Locations.Queues.Tasks
	name := queue + "/tasks/t1"

	created, err := api.Create(queue, &tasks.CreateTaskRequest{Task: httpTask(name)}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	if created.Name != name || created.ScheduleTime == "" || created.CreateTime == "" || created.View != "BASIC" {
		t.Fatalf("unexpected created task: %+v", created)
	}

	if created.DispatchDeadline != "600s" {
		t.Fatalf("dispatchDeadline default = %q, want 600s", created.DispatchDeadline)
	}

	_, err = api.Create(queue, &tasks.CreateTaskRequest{Task: httpTask(name)}).Context(ctx).Do()
	wantHTTPCode(t, err, http.StatusConflict)

	list, err := api.List(queue).Context(ctx).Do()
	if err != nil || len(list.Tasks) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}

	ran, err := api.Run(name, &tasks.RunTaskRequest{}).Context(ctx).Do()
	if err != nil || ran.DispatchCount != 1 || ran.LastAttempt == nil {
		t.Fatalf("run = %+v, %v", ran, err)
	}

	got, err := api.Get(name).Context(ctx).Do()
	if err != nil || got.DispatchCount != 1 {
		t.Fatalf("get = %+v, %v", got, err)
	}

	if _, err := api.Delete(name).Context(ctx).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	_, err = api.Get(name).Context(ctx).Do()
	wantHTTPCode(t, err, http.StatusNotFound)

	// A deleted name cannot be reused right away.
	_, err = api.Create(queue, &tasks.CreateTaskRequest{Task: httpTask(name)}).Context(ctx).Do()
	wantHTTPCode(t, err, http.StatusConflict)
}

func TestSDKTaskValidationAndPurge(t *testing.T) {
	svc := newTasksService(t)
	ctx := context.Background()
	queue := testParent + "/queues/v"

	if _, err := svc.Projects.Locations.Queues.Create(testParent, &tasks.Queue{Name: queue}).Context(ctx).Do(); err != nil {
		t.Fatalf("create queue: %v", err)
	}

	api := svc.Projects.Locations.Queues.Tasks

	_, err := api.Create(queue, &tasks.CreateTaskRequest{Task: &tasks.Task{}}).Context(ctx).Do()
	wantHTTPCode(t, err, http.StatusBadRequest)

	bad := httpTask("")
	bad.HttpRequest.Url = "ftp://x"
	_, err = api.Create(queue, &tasks.CreateTaskRequest{Task: bad}).Context(ctx).Do()
	wantHTTPCode(t, err, http.StatusBadRequest)

	far := httpTask("")
	far.ScheduleTime = "2999-01-01T00:00:00Z"
	_, err = api.Create(queue, &tasks.CreateTaskRequest{Task: far}).Context(ctx).Do()
	wantHTTPCode(t, err, http.StatusBadRequest)

	_, err = api.Create(testParent+"/queues/missing", &tasks.CreateTaskRequest{Task: httpTask("")}).Context(ctx).Do()
	wantHTTPCode(t, err, http.StatusNotFound)

	// Server-generated id when no name is given.
	gen, err := api.Create(queue, &tasks.CreateTaskRequest{Task: httpTask("")}).Context(ctx).Do()
	if err != nil || gen.Name == "" {
		t.Fatalf("generated task = %+v, %v", gen, err)
	}

	if _, err := svc.Projects.Locations.Queues.Purge(queue, &tasks.PurgeQueueRequest{}).Context(ctx).Do(); err != nil {
		t.Fatalf("purge: %v", err)
	}

	list, err := api.List(queue).Context(ctx).Do()
	if err != nil || len(list.Tasks) != 0 {
		t.Fatalf("tasks after purge = %+v, %v", list, err)
	}
}

func TestSDKQueueValidationAndRecreate(t *testing.T) {
	svc := newTasksService(t)
	ctx := context.Background()
	q := svc.Projects.Locations.Queues

	_, err := q.Create(testParent, &tasks.Queue{
		Name: testParent + "/queues/hot", RateLimits: &tasks.RateLimits{MaxDispatchesPerSecond: 501},
	}).Context(ctx).Do()
	wantHTTPCode(t, err, http.StatusBadRequest)

	_, err = q.Create(testParent, &tasks.Queue{
		Name: testParent + "/queues/rc", RetryConfig: &tasks.RetryConfig{MinBackoff: "20s", MaxBackoff: "10s"},
	}).Context(ctx).Do()
	wantHTTPCode(t, err, http.StatusBadRequest)

	// A queue name under another project is rejected, not rewritten.
	_, err = q.Create(testParent, &tasks.Queue{Name: "projects/other/locations/us-central1/queues/x"}).Context(ctx).Do()
	wantHTTPCode(t, err, http.StatusBadRequest)

	name := testParent + "/queues/again"
	if _, err = q.Create(testParent, &tasks.Queue{Name: name}).Context(ctx).Do(); err != nil {
		t.Fatalf("create: %v", err)
	}

	if _, err = q.Delete(name).Context(ctx).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	_, err = q.Create(testParent, &tasks.Queue{Name: name}).Context(ctx).Do()
	wantHTTPCode(t, err, http.StatusBadRequest)

	var ge *googleapi.Error
	if !errors.As(err, &ge) || !strings.Contains(ge.Body, "FAILED_PRECONDITION") {
		t.Fatalf("want FAILED_PRECONDITION status in body, got %v", err)
	}
}
