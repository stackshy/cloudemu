package cloudtasks_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/cloudtasks"
	"github.com/stackshy/cloudemu/v2/services/cloudtasks/driver"
)

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	src := cloudtasks.New(config.NewOptions())
	name := parent + "/queues/snap"

	if _, err := src.CreateQueue(context.Background(), driver.QueueConfig{
		Name:        name,
		RetryConfig: &driver.RetryConfig{MaxAttempts: 7},
	}); err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	if _, err := src.SetIamPolicy(context.Background(), name, driver.IAMPolicy{
		Bindings: []driver.IAMBinding{{Role: "roles/viewer", Members: []string{"user:x@y.com"}}},
	}); err != nil {
		t.Fatalf("SetIamPolicy: %v", err)
	}

	data, err := snapshottest.Take(context.Background(), src, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst := cloudtasks.New(config.NewOptions())
	if err := dst.Restore(context.Background(), data); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	q, err := dst.GetQueue(context.Background(), name)
	if err != nil {
		t.Fatalf("GetQueue after restore: %v", err)
	}

	if q.State != driver.StateRunning || q.RetryConfig.MaxAttempts != 7 {
		t.Fatalf("queue not restored faithfully: %+v", q)
	}

	pol, err := dst.GetIamPolicy(context.Background(), name)
	if err != nil {
		t.Fatalf("GetIamPolicy after restore: %v", err)
	}

	if len(pol.Bindings) != 1 || pol.Bindings[0].Role != "roles/viewer" {
		t.Fatalf("IAM policy not restored: %+v", pol)
	}
}

// TestSnapshotRestoreQueueUnsetFields: a queue made without an HTTP target has
// none after a restore either.
func TestSnapshotRestoreQueueUnsetFields(t *testing.T) {
	src, dst := cloudtasks.New(config.NewOptions()), cloudtasks.New(config.NewOptions())
	name := parent + "/queues/plain"

	if _, err := src.CreateQueue(t.Context(), driver.QueueConfig{Name: name}); err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	data, err := snapshottest.Take(t.Context(), src, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	if err := dst.Restore(t.Context(), data); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	q, err := dst.GetQueue(t.Context(), name)
	if err != nil {
		t.Fatalf("GetQueue after restore: %v", err)
	}

	if q.HTTPTarget != nil {
		t.Errorf("HTTPTarget after restore = %s, want nil", q.HTTPTarget)
	}
}
