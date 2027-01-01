// Package badkind names a codec family that does not exist.
package badkind

import (
	"context"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// Mock stores items.
type Mock struct{}

// Create starts an operation.
//
//cloudemu:operation longrunning
func (*Mock) Create(ctx context.Context) error { return nil }

func (*Mock) createOperation(ctx context.Context) (opdriver.Start, bool) {
	return opdriver.Start{}, false
}
