package compute

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestRetryableNeedsTheMethodOfTheURL(t *testing.T) {
	const (
		vms = "/compute/v1/projects/p/zones/us-central1-a/instances"
		vm  = vms + "/vm1"
	)

	for _, tc := range []struct {
		method, path string
		want         bool
	}{
		{http.MethodPost, vms, true},
		{http.MethodPut, vms, false},
		{http.MethodPatch, vms, false},
		{http.MethodDelete, vms, false},
		{http.MethodPost, vm + "/start", true},
		{http.MethodPut, vm + "/start", false},
		{http.MethodPatch, vm + "/start", false},
		{http.MethodDelete, vm + "/start", false},
		{http.MethodPatch, vm + "/updateShieldedInstanceConfig", true},
		{http.MethodPut, vm, true},
		{http.MethodDelete, vm, true},
		{http.MethodPost, vm, false},
		{http.MethodGet, vm, false},
	} {
		if _, got := retryable(httptest.NewRequest(tc.method, tc.path+"?requestId=r", nil)); got != tc.want {
			t.Errorf("%s %s: retryable = %t, want %t", tc.method, tc.path, got, tc.want)
		}
	}
}

// deletedOps keeps the names of the operations deleted from it.
type deletedOps struct {
	opdriver.Operations
	names []string
}

func (d *deletedOps) DeleteOperation(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	d.names = append(d.names, name)

	return nil
}

func TestForgetDeletesOnlyTheOperationOfItsRequest(t *testing.T) {
	ops := &deletedOps{}
	h := NewRetries(nil, ops)

	ctx, cancel := context.WithCancel(opdriver.WithSlot(t.Context()))
	cancel()

	h.forget(ctx)

	if len(ops.names) != 0 {
		t.Errorf("a request that recorded nothing deleted %v", ops.names)
	}

	opdriver.SlotFrom(ctx).Fill(opdriver.Operation{Name: "op-1"})
	h.forget(ctx)

	if !slices.Equal(ops.names, []string{"op-1"}) {
		t.Errorf("deleted %v, want op-1", ops.names)
	}
}
