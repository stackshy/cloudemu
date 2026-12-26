// Package driver defines the interface for Azure management locks
// (Microsoft.Authorization/locks).
package driver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// The lock levels a caller can set.
const (
	LevelCanNotDelete = "CanNotDelete"
	LevelReadOnly     = "ReadOnly"
)

// Lock is one management lock. Scope and Name keep the casing the caller used,
// so a lock's ARM id round-trips as addressed.
type Lock struct {
	Scope string
	Name  string
	Level string
	Notes string
}

// Locks is the management lock API. A lock is named by the scope it sits on and
// its own name, both matched in any casing.
//
//cloudemu:primary
type Locks interface {
	// CreateOrUpdateLock validates and stores a lock and reports whether it is new.
	CreateOrUpdateLock(ctx context.Context, lock Lock) (stored *Lock, created bool, err error)
	GetLock(ctx context.Context, lockScope, name string) (*Lock, error)
	// DeleteLock reports whether the lock existed.
	DeleteLock(ctx context.Context, lockScope, name string) (bool, error)
	// ListLocks lists the locks on a scope and on every scope beneath it.
	ListLocks(ctx context.Context, lockScope string) ([]Lock, error)
	// ListLocksAtScope lists the locks that apply at a scope: the ones on it and
	// on every scope above it.
	ListLocksAtScope(ctx context.Context, lockScope string) ([]Lock, error)
}

// Enforcement is what the server reads and keeps up to date on requests that
// are no lock operation. It takes no context: a fault on the lock operations
// must not reach those requests.
type Enforcement interface {
	// Covering returns the locks on path and on every scope above it.
	Covering(path string) []Lock
	// Under returns the locks on path and on every scope beneath it.
	Under(path string) []Lock
	// MoveTree moves the locks of a resource that moved to another group.
	MoveTree(mv scope.Move)
}
