// Package nochain has operations, but none takes a context.
package nochain

import "context"

type Mock struct{}

func (m *Mock) GetKey(name string) (string, error) { return "", nil }

func (m *Mock) Snapshot(ctx context.Context) error { return nil }
