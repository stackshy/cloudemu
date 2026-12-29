// Package namegone names an operation the package does not have.
package namegone

import "context"

// Mock stores items.
type Mock struct{}

// Get is wrapped.
func (*Mock) Get(ctx context.Context) error { return nil }

// GetFiltered names no operation.
//
//cloudemu:name Fetch
func (*Mock) GetFiltered(ctx context.Context) error { return nil }
