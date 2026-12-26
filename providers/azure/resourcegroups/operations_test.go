package resourcegroups

import (
	"errors"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// TestDeleteResourceGroupOperation: the operation of a failed delete says why;
// the delete of the same group later replaces that record, so its poll URL
// reports the newest delete.
func TestDeleteResourceGroupOperation(t *testing.T) {
	const poll = "/subscriptions/sub-1/operationresults/rg-1"

	opts := config.NewOptions()
	reg := operations.New(opts.Clock, operations.Limits{Total: 10})
	m := NewAPI(New(opts), intercept.New(opts, "azure", intercept.WithOperations(reg)), "resourcegroups")

	if err := m.RecordDelete(t.Context(), "sub-1", "RG-1", errors.New("disk busy")); err != nil {
		t.Fatal(err)
	}

	op, err := reg.GetOperation(t.Context(), poll)
	if err != nil || op.Err == nil || op.Err.Reason != "ResourceGroupDeletionBlocked" {
		t.Fatalf("operation = %+v, %v; want ResourceGroupDeletionBlocked", op, err)
	}

	if err := m.RecordDelete(t.Context(), "sub-1", "RG-1", nil); err != nil {
		t.Fatal(err)
	}

	if op, err = reg.GetOperation(t.Context(), poll); err != nil || op.Err != nil {
		t.Errorf("operation = %+v, %v; want the second delete's", op, err)
	}

	if ops, err := reg.ListOperations(t.Context(), "sub-1", opdriver.Filter{}); err != nil || len(ops) != 1 {
		t.Errorf("%d operations, %v; want 1", len(ops), err)
	}
}
