package memstore

import "sync"

// Cell holds one value behind its own lock, for state that is not keyed:
// a configuration block, a settings record. Load hands out the shared value;
// Mutate edits a copy and swaps it in, so a reader never sees a change under
// it.
type Cell[T any] struct {
	mu      sync.RWMutex
	v       T
	clone   func(T) T // nil when T is not a Cloner
	counter *Counter  // nil unless WithCounter
}

// NewCell returns a Cell holding v.
func NewCell[T any](v T, opts ...Option) *Cell[T] {
	return &Cell[T]{v: v, clone: clonerOf[T](), counter: optionsOf(opts).counter}
}

// Load returns the current value. It is shared and read-only.
func (c *Cell[T]) Load() T {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return c.v
}

// Mutate edits a copy of the value (a clone when T is a Cloner) under the
// write lock and stores it when fn returns nil. When fn fails the old value
// stays.
func (c *Cell[T]) Mutate(fn func(*T) error) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	v := copyOf(c.clone, c.v)
	if err := fn(&v); err != nil {
		c.counter.addShared(c.clone == nil)

		return err
	}

	c.v = v
	c.counter.add()

	return nil
}
