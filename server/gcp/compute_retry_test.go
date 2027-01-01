package gcp_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	gcpcompute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/googleapi"
)

// TestComputeRequestIDMakesARetrySafe sends instance changes twice with one
// requestId, as a client does that lost the first response.
func TestComputeRequestIDMakesARetrySafe(t *testing.T) {
	ctx := context.Background()

	c, err := gcpcompute.NewInstancesRESTClient(ctx, opsClientOpts(fullServer(t))...)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	str := func(s string) *string { return &s }
	insert := func(name, requestID string) (*gcpcompute.Operation, error) {
		return c.Insert(ctx, &computepb.InsertInstanceRequest{Project: opsProject, Zone: opsZone, RequestId: str(requestID),
			InstanceResource: &computepb.Instance{Name: str(name), MachineType: str("zones/" + opsZone + "/machineTypes/e2-small")}})
	}
	remove := func(requestID string) (*gcpcompute.Operation, error) {
		return c.Delete(ctx, &computepb.DeleteInstanceRequest{
			Project: opsProject, Zone: opsZone, Instance: "vm1", RequestId: str(requestID)})
	}
	// done checks a change and its retry are one operation.
	done := func(call func() (*gcpcompute.Operation, error), requestID string, targetID uint64) {
		t.Helper()

		first, err := call()
		if err != nil {
			t.Fatalf("first request: %v", err)
		}

		if got := first.Proto(); got.GetClientOperationId() != requestID || got.GetTargetId() != targetID {
			t.Errorf("clientOperationId %q, targetId %d, want %q, %d",
				got.GetClientOperationId(), got.GetTargetId(), requestID, targetID)
		}

		retry, err := call()
		if err != nil {
			t.Fatalf("retry: %v", err)
		}

		if retry.Name() != first.Name() {
			t.Errorf("retry returned operation %s, want %s", retry.Name(), first.Name())
		}
	}
	id := func(name string) uint64 {
		t.Helper()

		vm, err := c.Get(ctx, &computepb.GetInstanceRequest{Project: opsProject, Zone: opsZone, Instance: name})
		if err != nil {
			t.Fatalf("get %s: %v", name, err)
		}

		return vm.GetId()
	}

	const (
		insertID = "11111111-1111-4111-8111-111111111111"
		deleteID = "22222222-2222-4222-8222-222222222222"
		otherID  = "33333333-3333-4333-8333-333333333333"
	)

	op, err := insert("vm1", insertID)
	if err != nil {
		t.Fatal(err)
	}

	vm1 := id("vm1")

	done(func() (*gcpcompute.Operation, error) { return insert("vm1", insertID) }, insertID, vm1)

	if again, err := insert("vm1", insertID); err != nil || again.Name() != op.Name() {
		t.Errorf("insert retry: %v, %v", again, err)
	}

	if _, err := insert("vm1", otherID); !hasStatus(err, http.StatusConflict) {
		t.Errorf("an insert with another requestId: %v, want 409", err)
	}

	done(func() (*gcpcompute.Operation, error) { return remove(deleteID) }, deleteID, vm1)

	if _, err := remove(otherID); !is404(err) {
		t.Errorf("a delete with another requestId: %v, want 404", err)
	}

	// A failed request leaves nothing to repeat: the insert that conflicted
	// before runs now.
	if _, err := insert("vm1", otherID); err != nil {
		t.Fatalf("insert after a conflict: %v", err)
	}

	if id("vm1") == vm1 {
		t.Error("the new instance has the id of the deleted one")
	}
}

func hasStatus(err error, code int) bool {
	var gerr *googleapi.Error

	return errors.As(err, &gerr) && gerr.Code == code
}

// TestComputeRequestIDDoesNotHideAFailure retries an insert that fails after
// its instance exists: the boot disk is smaller than its image.
func TestComputeRequestIDDoesNotHideAFailure(t *testing.T) {
	ctx := context.Background()

	c, err := gcpcompute.NewInstancesRESTClient(ctx, opsClientOpts(fullServer(t))...)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	str := func(s string) *string { return &s }
	boot, sizeGb := true, int64(1)
	req := &computepb.InsertInstanceRequest{Project: opsProject, Zone: opsZone,
		RequestId: str("44444444-4444-4444-8444-444444444444"),
		InstanceResource: &computepb.Instance{Name: str("vm1"), MachineType: str("zones/" + opsZone + "/machineTypes/e2-small"),
			Disks: []*computepb.AttachedDisk{{Boot: &boot, InitializeParams: &computepb.AttachedDiskInitializeParams{
				DiskSizeGb: &sizeGb, SourceImage: str("projects/debian-cloud/global/images/family/debian-12")}}}}}

	for _, try := range []string{"insert", "retry"} {
		if op, err := c.Insert(ctx, req); err == nil {
			t.Errorf("%s: got operation %s, want an error", try, op.Name())
		}
	}
}

// TestComputeRequestIDMustBeAUUID sends an insert with ids that are no valid
// UUID. Each is refused, and the instance is not created.
func TestComputeRequestIDMustBeAUUID(t *testing.T) {
	ctx := context.Background()

	c, err := gcpcompute.NewInstancesRESTClient(ctx, opsClientOpts(fullServer(t))...)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	str := func(s string) *string { return &s }

	for _, id := range []string{"r", "00000000-0000-0000-0000-000000000000"} {
		_, err := c.Insert(ctx, &computepb.InsertInstanceRequest{Project: opsProject, Zone: opsZone, RequestId: str(id),
			InstanceResource: &computepb.Instance{Name: str("vm1"), MachineType: str("zones/" + opsZone + "/machineTypes/e2-small")}})
		if !hasStatus(err, http.StatusBadRequest) {
			t.Errorf("insert with requestId %q: %v, want 400", id, err)
		}

		if _, err := c.Get(ctx, &computepb.GetInstanceRequest{Project: opsProject, Zone: opsZone, Instance: "vm1"}); !is404(err) {
			t.Errorf("get after requestId %q: %v, want 404", id, err)
		}
	}
}
