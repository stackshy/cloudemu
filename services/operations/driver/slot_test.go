package driver_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestSlotFillsOnce(t *testing.T) {
	ctx := opdriver.WithSlot(t.Context())
	slot := opdriver.SlotFrom(ctx)

	_, ok := slot.Operation()
	assert.False(t, ok, "a new slot is empty")

	assert.True(t, slot.Fill(opdriver.Operation{Name: "first"}))
	assert.False(t, slot.Fill(opdriver.Operation{Name: "second"}), "a filled slot stays as it is")

	op, ok := opdriver.SlotFrom(ctx).Operation()
	assert.True(t, ok)
	assert.Equal(t, "first", op.Name)
}

// TestSlotOfLibraryCall: a context no server prepared has no slot, and code
// that uses it needs no check.
func TestSlotOfLibraryCall(t *testing.T) {
	slot := opdriver.SlotFrom(context.Background())

	assert.Nil(t, slot)
	assert.False(t, slot.Fill(opdriver.Operation{Name: "op"}))

	_, ok := slot.Operation()
	assert.False(t, ok)
}

// TestSlotOfInnerRequest: a request dispatched inside another one fills its
// own slot, not the outer one.
func TestSlotOfInnerRequest(t *testing.T) {
	outer := opdriver.WithSlot(t.Context())
	inner := opdriver.WithSlot(outer)

	assert.True(t, opdriver.SlotFrom(inner).Fill(opdriver.Operation{Name: "inner"}))

	_, ok := opdriver.SlotFrom(outer).Operation()
	assert.False(t, ok)
}

func TestWithoutSlot(t *testing.T) {
	ctx := opdriver.WithSlot(context.Background())

	assert.False(t, opdriver.SlotFrom(opdriver.WithoutSlot(ctx)).Fill(opdriver.Operation{Name: "inner"}))

	_, filled := opdriver.SlotFrom(ctx).Operation()
	assert.False(t, filled, "an inner call must not fill the request's slot")
	assert.True(t, opdriver.SlotFrom(ctx).Fill(opdriver.Operation{Name: "outer"}))
}
