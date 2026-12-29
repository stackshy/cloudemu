// Package nodescribe has a marker and no method that describes the operation.
package nodescribe

import (
	"context"
)

// Mock stores items.
type Mock struct{}

// Create starts an operation.
//
//cloudemu:operation lro
func (*Mock) Create(ctx context.Context) error { return nil }
