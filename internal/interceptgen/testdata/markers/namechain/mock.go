// Package namechain names a method that has another name itself.
package namechain

import "context"

// Mock stores items.
type Mock struct{}

// Get is wrapped.
func (*Mock) Get(ctx context.Context) error { return nil }

// GetFiltered is recorded as Get, so no operation has its name.
//
//cloudemu:name Get
func (*Mock) GetFiltered(ctx context.Context) error { return nil }

// GetSorted names a renamed method.
//
//cloudemu:name GetFiltered
func (*Mock) GetSorted(ctx context.Context) error { return nil }
