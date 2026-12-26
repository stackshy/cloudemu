// Package badsignature has describe methods that do not match their marked ones.
package badsignature

import (
	"context"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// Mock stores items.
type Mock struct{}

// Create starts an operation.
//
//cloudemu:operation lro
func (*Mock) Create(ctx context.Context, id string) (int, error) { return 0, nil }

func (*Mock) createOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return opdriver.Start{}, false
}
