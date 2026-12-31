// Package nameown names a method after itself.
package nameown

import "context"

// Mock stores items.
type Mock struct{}

// Get is wrapped.
func (*Mock) Get(ctx context.Context) error { return nil }

// GetFiltered already has that name.
//
//cloudemu:name GetFiltered
func (*Mock) GetFiltered(ctx context.Context) error { return nil }
