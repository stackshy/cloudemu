package cloudtasks_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/cloudtasks"
	"github.com/stackshy/cloudemu/v2/services/cloudtasks/driver"
)

func httpCfg(name string) *driver.TaskConfig {
	return &driver.TaskConfig{Name: name, HTTPRequest: json.RawMessage(`{"url":"https://example.com"}`)}
}

func TestTaskNameAndQueueNameReuseWindows(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := cloudtasks.New(config.NewOptions(config.WithClock(clock)))
	ctx := context.Background()
	queue := parent + "/queues/w"

	if _, err := m.CreateQueue(ctx, driver.QueueConfig{Name: queue}); err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	name := queue + "/tasks/a"
	if _, err := m.CreateTask(ctx, queue, httpCfg(name)); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	if err := m.DeleteTask(ctx, name); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}

	if _, err := m.CreateTask(ctx, queue, httpCfg(name)); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("recreate within window: want AlreadyExists, got %v", err)
	}

	clock.Advance(25 * time.Hour)

	if _, err := m.CreateTask(ctx, queue, httpCfg(name)); err != nil {
		t.Fatalf("recreate after window: %v", err)
	}

	if err := m.DeleteQueue(ctx, queue); err != nil {
		t.Fatalf("DeleteQueue: %v", err)
	}

	if _, err := m.CreateQueue(ctx, driver.QueueConfig{Name: queue}); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("recreate queue: want FailedPrecondition, got %v", err)
	}

	clock.Advance(8 * 24 * time.Hour)

	if _, err := m.CreateQueue(ctx, driver.QueueConfig{Name: queue}); err != nil {
		t.Fatalf("recreate queue after window: %v", err)
	}

	if l, _ := m.ListTasks(ctx, queue); len(l) != 0 {
		t.Fatalf("queue delete must cascade tasks, got %d", len(l))
	}
}

func TestQueueValidation(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	cases := map[string]driver.QueueConfig{
		"dps":     {RateLimits: &driver.RateLimits{MaxDispatchesPerSecond: 501}},
		"conc":    {RateLimits: &driver.RateLimits{MaxConcurrentDispatches: 5001}},
		"neg":     {RetryConfig: &driver.RetryConfig{MaxAttempts: -2}},
		"badDur":  {RetryConfig: &driver.RetryConfig{MinBackoff: "abc"}},
		"backoff": {RetryConfig: &driver.RetryConfig{MinBackoff: "5s", MaxBackoff: "1s"}},
		"ratio":   {StackdriverLoggingConfig: &driver.StackdriverLoggingConfig{SamplingRatio: 1.5}},
	}

	for name, cfg := range cases {
		cfg.Name = parent + "/queues/q-" + name
		if _, err := m.CreateQueue(ctx, cfg); !cerrors.IsInvalidArgument(err) {
			t.Errorf("%s: want InvalidArgument, got %v", name, err)
		}
	}

	// A failed patch must not mutate the stored queue.
	q := parent + "/queues/ok"
	if _, err := m.CreateQueue(ctx, driver.QueueConfig{Name: q}); err != nil {
		t.Fatal(err)
	}

	_, err := m.PatchQueue(ctx, driver.QueueConfig{Name: q, RateLimits: &driver.RateLimits{MaxDispatchesPerSecond: 900}},
		[]string{"rateLimits"})
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("patch: want InvalidArgument, got %v", err)
	}

	got, _ := m.GetQueue(ctx, q)
	if got.RateLimits.MaxDispatchesPerSecond != 500 {
		t.Fatalf("failed patch leaked into store: %+v", got.RateLimits)
	}
}

func TestTaskSnapshotRoundTrip(t *testing.T) {
	src := newMock()
	ctx := context.Background()
	queue := parent + "/queues/s"

	if _, err := src.CreateQueue(ctx, driver.QueueConfig{Name: queue}); err != nil {
		t.Fatal(err)
	}

	name := queue + "/tasks/x"
	if _, err := src.CreateTask(ctx, queue, httpCfg(name)); err != nil {
		t.Fatal(err)
	}

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := newMock()
	if err := dst.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	if _, err := dst.GetTask(ctx, name); err != nil {
		t.Fatalf("task lost across restore: %v", err)
	}
}
