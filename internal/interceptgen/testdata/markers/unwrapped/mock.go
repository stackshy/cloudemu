// Package unwrapped marks a method the chain never sees.
package unwrapped

import (
	"context"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// Mock stores items.
type Mock struct{}

// Get is wrapped.
func (*Mock) Get(ctx context.Context) error { return nil }

// Create stays off the chain.
//
//cloudemu:nointercept plumbing
//cloudemu:operation lro
func (*Mock) Create(ctx context.Context) error { return nil }

func (*Mock) createOperation(ctx context.Context) (opdriver.Start, bool) {
	return opdriver.Start{}, false
}
