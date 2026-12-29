// Package golden has one method marked //cloudemu:operation for every helper
// that records, and one marked //cloudemu:name.
package golden

import (
	"context"

	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// Item is a result.
type Item struct{ ID string }

// Mock stores items.
type Mock struct{}

// Create returns a value and an error.
//
//cloudemu:operation lro
func (*Mock) Create(ctx context.Context, cfg dbdriver.TableConfig) (*Item, error) {
	return &Item{}, nil
}

func (*Mock) createOperation(ctx context.Context, cfg dbdriver.TableConfig, item *Item) (opdriver.Start, bool) {
	return opdriver.Start{}, false
}

// Delete returns an error only and has a variadic parameter.
//
//cloudemu:operation compute
func (*Mock) Delete(ctx context.Context, id string, force ...bool) error { return nil }

func (*Mock) deleteOperation(ctx context.Context, id string, force []bool) (opdriver.Start, bool) {
	return opdriver.Start{}, false
}

// Push returns nothing.
//
//cloudemu:operation arm
func (*Mock) Push(context.Context) {}

func (*Mock) pushOperation(context.Context) (opdriver.Start, bool) { return opdriver.Start{}, false }

// Swap returns two values and an error, and has a parameter named out.
//
//cloudemu:operation workrequest
func (*Mock) Swap(ctx context.Context, out string) (a, b *Item, err error) { return nil, nil, nil }

func (*Mock) swapOperation(ctx context.Context, out string, a, b *Item) (opdriver.Start, bool) {
	return opdriver.Start{}, false
}

// Drop returns a value and no error.
//
//cloudemu:operation arm
func (*Mock) Drop(ctx context.Context, id string) bool { return true }

func (*Mock) dropOperation(ctx context.Context, id string, dropped bool) (opdriver.Start, bool) {
	return opdriver.Start{}, dropped
}

// Get is not long-running.
func (*Mock) Get(ctx context.Context, id string) (*Item, error) { return &Item{ID: id}, nil }

// GetFiltered is recorded as Get.
//
//cloudemu:name Get
func (*Mock) GetFiltered(_ context.Context, id, filter string) (*Item, error) {
	return &Item{ID: id}, nil
}
