// Package declared already has a NewAPI of its own.
package declared

import "context"

type Mock struct{}

func NewAPI() *Mock { return &Mock{} }

func (m *Mock) Get(ctx context.Context) error { return nil }
