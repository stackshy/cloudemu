package memstore

import (
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCellConcurrentLoadMutate runs Load and Mutate from 8 goroutines. Under
// -race any write to a value a reader holds is reported.
func TestCellConcurrentLoadMutate(t *testing.T) {
	const workers, rounds = 8, 500

	c := NewCell(&box{tags: map[string]string{}})

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for i := range rounds {
				if w%2 == 0 {
					err := c.Mutate(func(p **box) error {
						(*p).n++
						(*p).tags[fmt.Sprintf("k%d", i%8)] = fmt.Sprint(w)

						return nil
					})
					assert.NoError(t, err)

					continue
				}

				v := c.Load()
				for k, val := range v.tags {
					_ = k + val
				}
			}
		}()
	}

	wg.Wait()

	assert.Equal(t, workers/2*rounds, c.Load().n)
}

func TestCellMutateErrorKeepsValue(t *testing.T) {
	c := NewCell(&box{n: 1, tags: map[string]string{"k": "old"}})
	before := c.Load()

	err := c.Mutate(func(p **box) error { (*p).n = 2; (*p).tags["k"] = "lost"; return errRefused })
	require.ErrorIs(t, err, errRefused)

	after := c.Load()
	assert.Same(t, before, after)
	assert.Equal(t, 1, after.n)
	assert.Equal(t, "old", after.tags["k"])
}

func TestCellMutateValueWithoutCloner(t *testing.T) {
	c := NewCell(3)

	require.NoError(t, c.Mutate(func(p *int) error { *p++; return nil }))
	assert.Equal(t, 4, c.Load())
}
