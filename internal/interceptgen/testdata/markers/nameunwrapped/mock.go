// Package nameunwrapped names a method the chain never sees.
package nameunwrapped

import "context"

// Mock stores items.
type Mock struct{}

// Get is wrapped.
func (*Mock) Get(ctx context.Context) error { return nil }

// GetFiltered stays off the chain.
//
//cloudemu:nointercept plumbing
//cloudemu:name Get
func (*Mock) GetFiltered(ctx context.Context) error { return nil }
