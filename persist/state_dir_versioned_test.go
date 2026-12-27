package persist

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// counted is a service that says how often its state changed and counts how
// often it is frozen and encoded.
type counted struct {
	generation uint64
	frozen     int
	encoded    int
}

func (c *counted) Generation() uint64 { return c.generation }

func (c *counted) Snapshot(context.Context, snapshot.Options) (snapshot.Frozen, error) {
	c.frozen++

	return c, nil
}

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

	if svc.encoded != 1 {
		t.Errorf("encoded %d times, want 1", svc.encoded)
	}
}

// savedState returns the segment file of aws/counted.
func savedState(t *testing.T, d *StateDir) string {
	t.Helper()

	b, err := os.ReadFile(filepath.Join(d.data, d.manifest.Providers["aws"]["counted"].File))
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

// TestSaveEncodesWhatMayHaveChanged: a save skips a service only when it is the
// same instance at the same generation with its bodies.
func TestSaveEncodesWhatMayHaveChanged(t *testing.T) {
	svc := &counted{generation: 3}
	targets := map[string]Services{"aws": {"counted": svc}}
	file := filepath.Join(t.TempDir(), "state.json")
	d := openAndRestore(t, file, targets, none)

	saveNotes(t, d, targets, included())
	first := savedState(t, d)

	svc.generation++

	if !saveNotes(t, d, targets, included()) || svc.encoded != 2 || savedState(t, d) == first {
		t.Errorf("a new generation was not saved (%d encodes)", svc.encoded)
	}

	if saveNotes(t, d, targets, Options{}); svc.encoded != 3 {
		t.Errorf("a save without bodies encoded it %d times, want 3", svc.encoded)
	}

	if saveNotes(t, d, targets, included()); svc.encoded != 4 {
		t.Errorf("a save with bodies after one without encoded it %d times, want 4", svc.encoded)
	}

	// A reset or a restore builds a new instance, which may stand at any
	// generation.
	built := &counted{generation: svc.generation}
	targets["aws"]["counted"] = built

	if saveNotes(t, d, targets, included()); built.encoded != 1 {
		t.Errorf("a new instance was encoded %d times, want 1", built.encoded)
	}

	if err := d.Close(); err != nil {
		t.Fatal(err)
	}

	// The generations of an earlier run say nothing.
	d = openAndRestore(t, file, targets, none)

	if saveNotes(t, d, targets, included()); built.encoded != 2 {
		t.Errorf("the first save after a start encoded it %d times, want 2", built.encoded)
	}
}

// TestFreezeLeavesOutWhatIsSaved: with StateDir.Unchanged the state of an
// unchanged service is not even copied, and its file stays.
func TestFreezeLeavesOutWhatIsSaved(t *testing.T) {
	svc, other := &counted{}, newNote("one", "body")
	targets := map[string]Services{"aws": {"counted": svc}, "gcp": {"note": other}}
	d := openAndRestore(t, filepath.Join(t.TempDir(), "state.json"), targets, none)

	o := included()
	o.Unchanged = d.Unchanged

	saveNotes(t, d, targets, o)

	first := savedState(t, d)
	other.Text = "two"

	if !saveNotes(t, d, targets, o) {
		t.Error("the change of the other service was not saved")
	}

	if svc.frozen != 1 || savedState(t, d) != first {
		t.Errorf("frozen %d times, want 1, with the same file", svc.frozen)
	}

	svc.generation++

	if !saveNotes(t, d, targets, o) || svc.frozen != 2 {
		t.Errorf("a new generation was not saved (frozen %d times)", svc.frozen)
	}
}
