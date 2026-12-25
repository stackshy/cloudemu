package queue

import "context"

type Mock struct{}

func New() *Mock { return &Mock{} }

func (m *Mock) Send(ctx context.Context, body string) error { return nil }
