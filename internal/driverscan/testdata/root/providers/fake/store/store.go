package store

import "context"

type Mock struct{}

func New() *Mock { return &Mock{} }

func (m *Mock) GetObject(ctx context.Context, key string) ([]byte, error) { return nil, nil }

func (m *Mock) PutObject(ctx context.Context, key string, data []byte) error { return nil }

func (m *Mock) flush() {}

type blob struct{}

func (b blob) Extra(ctx context.Context) error { return nil }
