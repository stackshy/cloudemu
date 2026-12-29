package snapshottest

import (
	"errors"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var errGeneration = errors.New("generation")

// Call is one call of a service: a write changes its state and a read does not.
type Call struct {
	Name string
	Do   func() error
	Read bool
}

// MovesOnWrites makes the calls in order and fails unless every write moves the
// generation of s and every read leaves it.
func MovesOnWrites(s snapshot.Versioned, calls ...Call) error {
	for _, c := range calls {
		before := s.Generation()

		if err := c.Do(); err != nil {
			return fmt.Errorf("%s: %w", c.Name, err)
		}

		if moved := s.Generation() != before; moved == c.Read {
			return fmt.Errorf("%w after %s: moved %v, want %v", errGeneration, c.Name, moved, !c.Read)
		}
	}

	return nil
}
