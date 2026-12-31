package memstore

import (
	"errors"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCounterCountsStoreWrites(t *testing.T) {
	c := NewCounter()
	s := New[int](WithCounter(c))
	fail := errors.New("no")

	steps := []struct {
		name string
		do   func()
		add  uint64
	}{
		{"Set", func() { s.Set("a", 1) }, 1},
		{"SetIfAbsent of a new key", func() { s.SetIfAbsent("b", 1) }, 1},
		{"SetIfAbsent of an old key", func() { s.SetIfAbsent("b", 2) }, 0},
		{"Update", func() { s.Update("a", func(v int) int { return v + 1 }) }, 1},
		{"Update of no key", func() { s.Update("x", func(v int) int { return v }) }, 0},
		{"Mutate", func() { _, _ = s.Mutate("a", func(v *int) error { *v++; return nil }) }, 1},
		{"failed Mutate of a value without Clone", func() { _, _ = s.Mutate("a", func(*int) error { return fail }) }, 1},
		{"UpdateOrDelete that keeps", func() { s.UpdateOrDelete("a", func(v int) (int, bool) { return v, true }) }, 1},
		{"UpdateOrDelete that deletes", func() { s.UpdateOrDelete("a", func(v int) (int, bool) { return v, false }) }, 1},
		{"Delete", func() { s.Delete("b") }, 1},
		{"Delete of no key", func() { s.Delete("b") }, 0},
		{"LoadSnapshot", func() { require.NoError(t, s.LoadSnapshot([]byte(`{"a":1,"b":2}`))) }, 2},
		{"DeleteWhere", func() { _, _ = s.DeleteWhere(func(k string, _ int) (bool, error) { return k == "a", nil }) }, 1},
		{"AddView", func() { s.AddView("v", func(k string, _ int) (string, bool) { return k, true }) }, 0},
		{"reads", func() {
			s.Get("b")
			s.All()
			s.SortedValues()
			s.Freeze()
			s.RangeFrom("", 1, func(string, int) bool { return true })
		}, 0},
		{"Clear", s.Clear, 1},
		{"Clear of nothing", s.Clear, 0},
	}

	for _, step := range steps {
		before := c.Load()
		step.do()
		assert.Equal(t, step.add, c.Load()-before, step.name)
	}
}

func TestCounterCountsCellWrites(t *testing.T) {
	c := NewCounter()
	cell := NewCell(1, WithCounter(c))

	cell.Load()
	assert.Zero(t, c.Load())

	require.NoError(t, cell.Mutate(func(v *int) error { *v = 2; return nil }))
	assert.Equal(t, uint64(1), c.Load())

	require.Error(t, cell.Mutate(func(*int) error { return errors.New("no") }))
	assert.Equal(t, uint64(2), c.Load(), "a failed edit of a value without Clone")
}

// TestCounterLeavesOutFailedEditOfClone: fn edits a clone, so an error leaves
// the stored value as it was.
func TestCounterLeavesOutFailedEditOfClone(t *testing.T) {
	c := NewCounter()
	s, cell := New[*box](WithCounter(c)), NewCell(&box{}, WithCounter(c))
	s.Set("a", &box{})

	before := c.Load()
	fail := func(**box) error { return errors.New("no") }

	_, err := s.Mutate("a", fail)
	require.Error(t, err)
	require.Error(t, cell.Mutate(fail))
	assert.Equal(t, before, c.Load())
}

// TestCounterSharedByStores writes to two stores and a cell of one service at
// once: no write is lost.
func TestCounterSharedByStores(t *testing.T) {
	const workers, rounds = 8, 200

	c := NewCounter()
	a, b, cell := New[int](WithCounter(c)), New[int](WithCounter(c)), NewCell(0, WithCounter(c))

	var wg sync.WaitGroup

	for w := range workers {
		wg.Go(func() {
			for i := range rounds {
				key := strconv.Itoa(w) + "/" + strconv.Itoa(i)
				a.Set(key, i)
				b.Set(key, i)
				_ = cell.Mutate(func(v *int) error { *v++; return nil })
			}
		})
	}

	wg.Wait()

	assert.Equal(t, uint64(3*workers*rounds), c.Load())
}
