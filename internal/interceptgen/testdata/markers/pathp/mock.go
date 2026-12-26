// Package pathp marks a method that returns its operation.
package pathp

import (
	"context"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// Mock stores items.
type Mock struct{}

// Create returns the operation it recorded.
//
//cloudemu:operation lro
func (*Mock) Create(ctx context.Context) (*opdriver.Operation, error) { return nil, nil }

func (*Mock) createOperation(ctx context.Context, out *opdriver.Operation) (opdriver.Start, bool) {
	return opdriver.Start{}, false
}
