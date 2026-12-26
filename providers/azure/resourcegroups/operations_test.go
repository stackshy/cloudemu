package resourcegroups

import (
	"context"
	"errors"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestDeleteResourceGroupOperation: a failed delete puts the group back and
// its operation says why; the delete of the same group later replaces that
// record, so its poll URL reports the newest delete.
func TestDeleteResourceGroupOperation(t *testing.T) {
	const poll = "/subscriptions/sub-1/operationresults/rg-1"

	opts := config.NewOptions()
	reg := operations.New(opts.Clock, operations.Limits{Total: 10})
	m := NewAPI(New(opts), intercept.New(opts, "azure", intercept.WithOperations(reg)), "resourcegroups")

	if _, err := m.DeleteResourceGroup(t.Context(), "sub-1", "RG-1"); !cerrors.IsNotFound(err) {
		t.Fatalf("delete of a missing group = %v, want NotFound", err)
	}

	m.Put("sub-1", "RG-1", map[string]any{"location": "eastus"})

	busy := errors.New("disk busy")
	setMembers(m.Mock, func(context.Context, scope.Scope) error { return busy })

	if existed, err := m.DeleteResourceGroup(t.Context(), "sub-1", "RG-1"); err != nil || !existed {
		t.Fatalf("delete = %v, %v; want it accepted", existed, err)
	}

	if !m.Exists("sub-1", "rg-1") {
		t.Error("the group is gone after a failed delete")
	}

	op, err := reg.GetOperation(t.Context(), poll)
	if err != nil || op.Err == nil || op.Err.Reason != "ResourceGroupDeletionBlocked" {
		t.Fatalf("operation = %+v, %v; want ResourceGroupDeletionBlocked", op, err)
	}

	busy = nil

	if _, err := m.DeleteResourceGroup(t.Context(), "sub-1", "RG-1"); err != nil {
		t.Fatal(err)
	}

	if op, err = reg.GetOperation(t.Context(), poll); err != nil || op.Err != nil {
		t.Errorf("operation = %+v, %v; want the second delete's", op, err)
	}

	if ops, err := reg.ListOperations(t.Context(), "sub-1", opdriver.Filter{}); err != nil || len(ops) != 1 {
		t.Errorf("%d operations, %v; want 1", len(ops), err)
	}
}
