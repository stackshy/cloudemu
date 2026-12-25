package handlerstate

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

type fakePersister struct {
	mu     sync.Mutex
	state  string
	assets []bool // the includeAssets of every export
}

func (f *fakePersister) ExportState(includeAssets bool) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.assets = append(f.assets, includeAssets)

	return json.Marshal(f.state)
}

func (f *fakePersister) ImportState(raw json.RawMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	return json.Unmarshal(raw, &f.state)
}

func TestRestoreBeforeAndAfterRegister(t *testing.T) {
	ctx := context.Background()
	src := New()
	srcP := &fakePersister{state: "kept"}

	if err := src.Register("h", srcP); err != nil {
		t.Fatal(err)
	}

	snap, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("handler registered first", func(t *testing.T) {
		dst, p := New(), &fakePersister{}
		if err := dst.Register("h", p); err != nil {
			t.Fatal(err)
		}

		if err := dst.Restore(ctx, snap); err != nil || p.state != "kept" {
			t.Errorf("Restore = %v, state %q, want kept", err, p.state)
		}
	})

	t.Run("restore first", func(t *testing.T) {
		dst, p := New(), &fakePersister{}
		if err := dst.Restore(ctx, snap); err != nil {
			t.Fatal(err)
		}

		if err := dst.Register("h", p); err != nil || p.state != "kept" {
			t.Errorf("Register = %v, state %q, want kept", err, p.state)
		}
	})

	t.Run("blob of an unregistered handler survives a later snapshot", func(t *testing.T) {
		dst := New()
		if err := dst.Restore(ctx, snap); err != nil {
			t.Fatal(err)
		}

		again, err := snapshottest.Take(ctx, dst, snapshot.Options{})
		if err != nil || string(again.State) != string(snap.State) {
			t.Errorf("snapshot = %s, %v, want %s", again.State, err, snap.State)
		}
	})
}

// TestSnapshotPassesIncludeAssets: a metadata-only snapshot
// (--persist-metadata-only) asks every handler to leave its file bytes out,
// as the S3 snapshot leaves object bodies out.
func TestSnapshotPassesIncludeAssets(t *testing.T) {
	ctx := context.Background()
	m, p := New(), &fakePersister{}

	if err := m.Register("h", p); err != nil {
		t.Fatal(err)
	}

	for _, include := range []bool{false, true} {
		if _, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: include}); err != nil {
			t.Fatal(err)
		}
	}

	if len(p.assets) != 2 || p.assets[0] || !p.assets[1] {
		t.Fatalf("ExportState got includeAssets %v, want [false true]", p.assets)
	}
}
