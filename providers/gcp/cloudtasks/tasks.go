package cloudtasks

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudtasks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	queueNameReuseWindow = 7 * 24 * time.Hour
	taskNameReuseWindow  = 24 * time.Hour
	maxScheduleAhead     = 30 * 24 * time.Hour

	minDispatchDeadline = 15.0
	maxHTTPDeadline     = 30 * 60.0
	maxAppEngineDeadl   = 24*3600 + 15.0
	defaultHTTPDeadline = "600s"
	maxURLLen           = 2083
)

// CreateTask stores a task on an existing queue.
func (m *Mock) CreateTask(_ context.Context, queue string, cfg *driver.TaskConfig) (*driver.Task, error) {
	requested := cfg.Name
	if !strings.HasPrefix(requested, queue+"/tasks/") {
		requested = scope.ByProjectID(requested, m.projectID)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.queues.Has(queue) {
		return nil, cerrors.New(cerrors.NotFound, "Queue does not exist.")
	}

	now := m.opts.Clock.Now()

	name, err := m.taskName(queue, requested)
	if err != nil {
		return nil, err
	}

	t := &driver.Task{
		Name:                 name,
		CreateTime:           now.Truncate(time.Second),
		DispatchDeadline:     cfg.DispatchDeadline,
		HTTPRequest:          slices.Clone(cfg.HTTPRequest),
		AppEngineHTTPRequest: slices.Clone(cfg.AppEngineHTTPRequest),
		ScheduleTime:         cfg.ScheduleTime,
	}

	if t.ScheduleTime.IsZero() {
		t.ScheduleTime = now
	}

	if t.ScheduleTime.After(now.Add(maxScheduleAhead)) {
		return nil, invalid("Task schedule_time cannot be more than 30 days in the future")
	}

	if err := validateTask(t); err != nil {
		return nil, err
	}

	if m.tasks.Has(name) {
		return nil, cerrors.New(cerrors.AlreadyExists, "Requested entity already exists")
	}

	if at, ok := m.taskTombs[name]; ok && now.Before(at.Add(taskNameReuseWindow)) {
		return nil, cerrors.New(cerrors.AlreadyExists,
			"The task cannot be created because a task with this name existed too recently. Task names can be reused after up to 24 hours.")
	}

	m.tasks.Set(name, t)

	return t.Clone(), nil
}

// taskName resolves the full task name, generating an id when none is given and
// rejecting a name that is malformed or belongs to a different queue.
func (m *Mock) taskName(queue, name string) (string, error) {
	if name == "" {
		return fmt.Sprintf("%s/tasks/%d", queue, m.opts.Clock.Now().UnixNano()), nil
	}

	id, ok := strings.CutPrefix(name, queue+"/tasks/")
	if !ok || id == "" || strings.Contains(id, "/") {
		return "", invalid("Task name %q must be of the form %s/tasks/{task}", name, queue)
	}

	if len(id) > maxTaskIDLen || !taskIDRe.MatchString(id) {
		return "", invalid("Task ID %q must contain only letters, numbers, hyphens and underscores and be at most %d characters",
			id, maxTaskIDLen)
	}

	return name, nil
}

// validateTask checks the message type, target URL and dispatch deadline.
func validateTask(t *driver.Task) error {
	hasHTTP, hasAE := len(t.HTTPRequest) > 0, len(t.AppEngineHTTPRequest) > 0

	switch {
	case hasHTTP && hasAE:
		return invalid("Task must set only one of http_request and app_engine_http_request")
	case !hasHTTP && !hasAE:
		return invalid("Task must set one of http_request or app_engine_http_request")
	case hasHTTP:
		if err := validateHTTPRequest(t.HTTPRequest); err != nil {
			return err
		}

		if t.DispatchDeadline == "" {
			t.DispatchDeadline = defaultHTTPDeadline
		}
	}

	return validateDeadline(t.DispatchDeadline, hasHTTP)
}

func validateHTTPRequest(raw json.RawMessage) error {
	var req struct {
		URL string `json:"url"`
	}

	if err := json.Unmarshal(raw, &req); err != nil {
		return invalid("Task http_request is malformed: %v", err)
	}

	if !strings.HasPrefix(req.URL, "http://") && !strings.HasPrefix(req.URL, "https://") {
		return invalid("Task http_request url must begin with http:// or https://")
	}

	if len(req.URL) > maxURLLen {
		return invalid("Task http_request url must be at most %d characters", maxURLLen)
	}

	return nil
}

func validateDeadline(d string, httpTask bool) error {
	if d == "" {
		return nil
	}

	secs, ok := parseDuration(d)
	if !ok {
		return invalid("Task dispatch_deadline %q is not a valid duration", d)
	}

	limit := maxAppEngineDeadl
	if httpTask {
		limit = maxHTTPDeadline
	}

	if (secs != 0 || httpTask) && (secs < minDispatchDeadline || secs > limit) {
		return invalid("Task dispatch_deadline must be between 15s and %ds", int64(limit))
	}

	return nil
}

// GetTask returns a task by its full resource name.
func (m *Mock) GetTask(_ context.Context, name string) (*driver.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, ok := m.tasks.Get(name)
	if !ok {
		return nil, taskNotFound()
	}

	return t.Clone(), nil
}

// ListTasks returns the tasks of a queue in name order.
func (m *Mock) ListTasks(_ context.Context, queue string) ([]driver.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.queues.Has(queue) {
		return nil, cerrors.New(cerrors.NotFound, "Queue does not exist.")
	}

	prefix := queue + "/tasks/"
	out := []driver.Task{}

	for _, t := range m.tasks.SortedValues() {
		if strings.HasPrefix(t.Name, prefix) {
			out = append(out, *t.Clone())
		}
	}

	return out, nil
}

// DeleteTask removes a task and reserves its name for an hour.
func (m *Mock) DeleteTask(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.tasks.Has(name) {
		return taskNotFound()
	}

	m.tasks.Delete(name)
	m.taskTombs[name] = m.opts.Clock.Now()

	return nil
}

// RunTask records a forced dispatch attempt now. It works on a paused queue.
func (m *Mock) RunTask(_ context.Context, name string) (*driver.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, ok := m.tasks.Get(name)
	if !ok {
		return nil, taskNotFound()
	}

	t = t.Clone()

	now := m.opts.Clock.Now()
	if t.FirstAttemptTime.IsZero() {
		t.FirstAttemptTime = now
	}

	t.LastAttemptTime = now
	t.DispatchCount++
	t.ScheduleTime = now

	m.tasks.Set(name, t)

	return t.Clone(), nil
}

func taskNotFound() error {
	return cerrors.New(cerrors.NotFound, "Requested entity was not found.")
}

// dropQueueTasks removes every task of a queue, reserving each name. The caller
// holds m.mu.
func (m *Mock) dropQueueTasks(queue string) {
	prefix := queue + "/tasks/"
	now := m.opts.Clock.Now()

	for _, k := range m.tasks.Keys() {
		if strings.HasPrefix(k, prefix) {
			m.tasks.Delete(k)
			m.taskTombs[k] = now
		}
	}
}
