// Package noreason marks a method without saying why.
package noreason

import "context"

type Mock struct{}

//cloudemu:nointercept
func (m *Mock) Get(ctx context.Context) error { return nil }
