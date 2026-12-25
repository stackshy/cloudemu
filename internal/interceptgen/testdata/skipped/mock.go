// Package skipped has no method to intercept, so it gets no generated file.
package skipped

import "context"

//cloudemu:nointercept only plumbing
type Mock struct{}

func (m *Mock) Region() string { return "" }

func (m *Mock) Snapshot(ctx context.Context) error { return nil }

//cloudemu:nointercept called only by the token verifier
func (m *Mock) VerifyToken(ctx context.Context, token string) error { return nil }
