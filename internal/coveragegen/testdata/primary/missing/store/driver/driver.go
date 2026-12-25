package driver

import "context"

// Store would be the surface, but nothing marks it.
type Store interface {
	Get(ctx context.Context, key string) ([]byte, error)
}

// Watcher is an optional capability.
type Watcher interface {
	Watch(ctx context.Context, key string) error
}
