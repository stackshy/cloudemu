// Package client declares a session interface in another package.
package client

import "context"

type Base interface {
	Do(ctx context.Context) error
}

type Session interface {
	Base
}
