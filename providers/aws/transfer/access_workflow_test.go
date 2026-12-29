package transfer

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/transfer/driver"
)

const testRoleARN = "arn:aws:iam::123456789012:role/transfer"

func TestAccessWorkflowSnapshotAndCascade(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())

	sid, err := m.CreateServer(ctx, driver.Server{})
	if err != nil {
		t.Fatalf("CreateServer: %v", err)
	}

	if err = m.CreateAccess(ctx, driver.Access{ServerID: sid, ExternalID: "S-1-5-21-1", Role: testRoleARN}); err != nil {
		t.Fatalf("CreateAccess: %v", err)
	}

	wid, err := m.CreateWorkflow(ctx, driver.Workflow{
		Steps: []driver.WorkflowStep{{Type: driver.StepTypeDelete, Delete: &driver.DeleteStepDetails{Name: "d"}}},
		Tags:  map[string]string{"a": "b"},
	})
	if err != nil {
		t.Fatalf("CreateWorkflow: %v", err)
	}

	snap, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	m2 := New(config.NewOptions())
	if err = m2.Restore(ctx, snap); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	if _, err = m2.DescribeAccess(ctx, sid, "S-1-5-21-1"); err != nil {
		t.Fatalf("restored access: %v", err)
	}

	w, err := m2.DescribeWorkflow(ctx, wid)
	if err != nil || w.Tags["a"] != "b" {
		t.Fatalf("restored workflow = %+v, %v", w, err)
	}

	if err = m.DeleteServer(ctx, sid); err != nil {
		t.Fatalf("DeleteServer: %v", err)
	}

	if n := len(m.accesses.Keys()); n != 0 {
		t.Fatalf("accesses after server delete = %d, want 0", n)
	}
}
