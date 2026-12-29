package driver

import "context"

// Store is the service's surface.
//
//cloudemu:primary
type Store interface {
	Get(ctx context.Context, key string) ([]byte, error)
	Put(ctx context.Context, key string, value []byte) error
	Delete(ctx context.Context, key string) error
}

// Watcher is larger than Store, but an optional capability.
type Watcher interface {
	Watch(ctx context.Context, key string) error
	Unwatch(ctx context.Context, key string) error
	Events(ctx context.Context) ([]string, error)
	Ack(ctx context.Context, id string) error
}
