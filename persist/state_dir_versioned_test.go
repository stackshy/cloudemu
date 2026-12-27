package persist

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// counted is a service that says how often its state changed and counts how
// often it is encoded.
type counted struct {
	generation uint64
	encoded    int
}

func (c *counted) Generation() uint64 { return c.generation }

func (c *counted) Snapshot(context.Context, snapshot.Options) (snapshot.Frozen, error) { return c, nil }

func (*counted) Restore(context.Context, snapshot.Segment) error { return nil }

func (c *counted) Encode(_ context.Context, e *snapshot.Encoder) error {
	c.encoded++

	return e.State(c.generation)
}

func TestSaveSkipsEncodeOfUnchangedService(t *testing.T) {
	svc := &counted{}
	targets := map[string]Services{"aws": {"counted": svc}}
	d := openAndRestore(t, filepath.Join(t.TempDir(), "state.json"), targets, none)

	saveNotes(t, d, targets, included())
	saveNotes(t, d, targets, included())

	gap := &servetest.Gap{Issues: []string{"B4"}, Symptom: "encoded 2 times, want 1"}

	servetest.Expect(t, gap, "two saves of an unchanged service", func() error {
		if svc.encoded != 1 {
			return fmt.Errorf("encoded %d times, want 1", svc.encoded)
		}

		return nil
	})
}
