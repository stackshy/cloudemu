// Package stalemark still carries the Mock marker after its operations got a
// context.
package stalemark

import "context"

// Mock stores keys.
//
//cloudemu:nointercept no driver takes a context yet
type Mock struct{}

func (m *Mock) GetKey(ctx context.Context, name string) (string, error) { return "", nil }
