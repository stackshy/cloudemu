package memstore

import (
	"errors"
	"fmt"
	"maps"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// box is a stored pointer type with a reference field and a Clone.
type box struct {
	n    int
	tags map[string]string
}

func (b *box) Clone() *box {
	if b == nil {
		return nil
	}

	c := *b
	c.tags = maps.Clone(b.tags)

	return &c
}

var errRefused = errors.New("refused")

func TestMutate(t *testing.T) {
	tests := []struct {
		name      string
		key       string
		fn        func(**box) error
		wantFound bool
		wantErr   error
		wantN     int
		wantTag   string
	}{
		{
			name:      "edit is stored",
			key:       "a",
			fn:        func(p **box) error { (*p).n = 2; (*p).tags["k"] = "new"; return nil },
			wantFound: true, wantN: 2, wantTag: "new",
		},
		{
			name:      "fn error keeps the old value",
			key:       "a",
			fn:        func(p **box) error { (*p).n = 9; (*p).tags["k"] = "lost"; return errRefused },
			wantFound: true, wantErr: errRefused, wantN: 1, wantTag: "old",
		},
		{
			name:      "missing key does not call fn",
			key:       "missing",
			fn:        func(**box) error { panic("fn called for a missing key") },
			wantFound: false, wantN: 1, wantTag: "old",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := New[*box]()
			s.Set("a", &box{n: 1, tags: map[string]string{"k": "old"}})

			found, err := s.Mutate(tc.key, tc.fn)
			assert.Equal(t, tc.wantFound, found)
			require.ErrorIs(t, err, tc.wantErr)

			got, _ := s.Get("a")
			assert.Equal(t, tc.wantN, got.n)
			assert.Equal(t, tc.wantTag, got.tags["k"])
		})
	}
}

// TestMutateCloneIsolation: a value a reader got before a write never
// changes, through Mutate, Update or UpdateOrDelete.
func TestMutateCloneIsolation(t *testing.T) {
	writes := map[string]func(s *Store[*box]){
		"Mutate": func(s *Store[*box]) {
			_, _ = s.Mutate("a", func(p **box) error { (*p).tags["k"] = "new"; (*p).n = 2; return nil })
		},
		"Update": func(s *Store[*box]) {
			s.Update("a", func(b *box) *box { b.tags["k"] = "new"; b.n = 2; return b })
		},
		"UpdateOrDelete": func(s *Store[*box]) {
			s.UpdateOrDelete("a", func(b *box) (*box, bool) { b.tags["k"] = "new"; b.n = 2; return b, true })
		},
	}

	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			s := New[*box]()
			s.Set("a", &box{n: 1, tags: map[string]string{"k": "old"}})

			before, _ := s.Get("a")
			write(s)

			assert.Equal(t, 1, before.n, "reader's value changed")
			assert.Equal(t, "old", before.tags["k"], "reader's map changed")

			after, _ := s.Get("a")
			assert.Equal(t, 2, after.n)
			assert.Equal(t, "new", after.tags["k"])
		})
	}
}

// TestMutateWithoutCloner: a value type with no Clone is copied by value, so
// Mutate still edits a copy and a failed edit keeps the old value.
func TestMutateWithoutCloner(t *testing.T) {
	type plain struct{ n int }

	s := New[plain]()
	s.Set("a", plain{n: 1})

	found, err := s.Mutate("a", func(p *plain) error { p.n = 5; return errRefused })
	assert.True(t, found)
	require.ErrorIs(t, err, errRefused)

	got, _ := s.Get("a")
	assert.Equal(t, 1, got.n)

	_, err = s.Mutate("a", func(p *plain) error { p.n = 5; return nil })
	require.NoError(t, err)

	got, _ = s.Get("a")
	assert.Equal(t, 5, got.n)
}

// TestMutateConcurrentReaders runs Mutate, Update, Get and All on one key
// from 8 goroutines. Under -race a write to a value a reader holds is
// reported.
func TestMutateConcurrentReaders(t *testing.T) {
	const workers, rounds = 8, 300

	s := New[*box]()
	s.Set("a", &box{tags: map[string]string{}})

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for i := range rounds {
				switch (w + i) % 4 {
				case 0:
					_, _ = s.Mutate("a", func(p **box) error { (*p).n++; (*p).tags[fmt.Sprint(i%8)] = "v"; return nil })
				case 1:
					s.Update("a", func(b *box) *box { b.tags["u"] = fmt.Sprint(i); return b })
				case 2:
					b, _ := s.Get("a")
					for k, v := range b.tags {
						_ = k + v
					}
				default:
					for _, b := range s.All() {
						_ = len(b.tags)
					}
				}
			}
		}()
	}

	wg.Wait()
}
