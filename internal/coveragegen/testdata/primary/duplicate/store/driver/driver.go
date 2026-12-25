package driver

import "context"

// Store is the service's surface.
//
//cloudemu:primary
type Store interface {
	Get(ctx context.Context, key string) ([]byte, error)
}

// Watcher is marked too.
//
//cloudemu:primary
type Watcher interface {
	Watch(ctx context.Context, key string) error
}
