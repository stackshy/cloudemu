package idempotency

import (
	"context"
	"slices"
	"sync"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// Keys orders the callers that work on the same key and lets the others pass.
// Do uses one for the tokens of a Store. A provider keeps one for the calls
// that reach a real engine (a database, a container, an object store): such a
// call can take seconds, so it must not run under the provider's lock, and
// two on the same resource must not overlap, or a create could start what a
// delete is removing. The provider holds the resource's key from before the
// engine call until its record is changed, and takes its lock only to read and
// to change records.
//
// It is one read-write lock per key in use. The zero value is ready to use. It
// must not be copied.
type Keys struct {
	mu   sync.Mutex
	held map[string]*keyLock
}

// keyLock is the lock of one key; users counts its holders and waiters, so it
// goes away with the last one.
type keyLock struct {
	mu    sync.RWMutex
	users int
}

// HoldKeys takes keys for one caller at a time and returns the function that
// gives them back. Duplicates count once, and the keys are taken in sorted
// order, so two callers that name the same keys cannot deadlock; a caller
// never takes more keys while it holds some. A caller that has to wait parks
// its write scope, so it must hold no provider lock.
func (k *Keys) HoldKeys(ctx context.Context, keys ...string) (release func()) {
	sorted := slices.Compact(slices.Sorted(slices.Values(keys)))
	entries := make([]*keyLock, len(sorted))

	for i, key := range sorted {
		entries[i] = k.use(key)

		wait(ctx, entries[i].mu.TryLock, entries[i].mu.Lock)
	}

	return sync.OnceFunc(func() {
		for i, key := range sorted {
			entries[i].mu.Unlock()
			k.drop(key, entries[i])
		}
	})
}

// ShareKey takes key together with other readers: it waits for the caller
// that holds the key alone, and that caller waits for it. The same rules as
// for HoldKeys apply.
func (k *Keys) ShareKey(ctx context.Context, key string) (release func()) {
	e := k.use(key)

	wait(ctx, e.mu.TryRLock, e.mu.RLock)

	return sync.OnceFunc(func() {
		e.mu.RUnlock()
		k.drop(key, e)
	})
}

func (k *Keys) TryHoldKey(key string) func() {
	e := k.use(key)
	if !e.mu.TryLock() {
		k.drop(key, e)
		return nil
	}

	return sync.OnceFunc(func() {
		e.mu.Unlock()
		k.drop(key, e)
	})
}

func (k *Keys) TryShareKey(key string) func() {
	e := k.use(key)
	if !e.mu.TryRLock() {
		k.drop(key, e)
		return nil
	}

	return sync.OnceFunc(func() {
		e.mu.RUnlock()
		k.drop(key, e)
	})
}

func (k *Keys) use(key string) *keyLock {
	k.mu.Lock()
	defer k.mu.Unlock()

	e, ok := k.held[key]
	if !ok {
		if k.held == nil {
			k.held = map[string]*keyLock{}
		}

		e = &keyLock{}
		k.held[key] = e
	}

	e.users++

	return e
}

func (k *Keys) drop(key string, e *keyLock) {
	k.mu.Lock()
	defer k.mu.Unlock()

	e.users--
	if e.users == 0 {
		delete(k.held, key)
	}
}

// wait takes a lock, parking ctx's write scope only when it is not free.
func wait(ctx context.Context, try func() bool, lock func()) {
	if try() {
		return
	}

	resume := snapshot.Park(ctx)
	defer resume()

	lock()
}
