package databricks

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

// workspaceObjects is one kind of object a workspace holds.
type workspaceObjects struct {
	// add makes one more object named by n.
	add func(ctx context.Context, m *Mock, ws string, n int) error
	// read returns everything the workspace has of the kind, one line each.
	read func(ctx context.Context, m *Mock, ws string) ([]string, error)
	// lines is how many lines of read one add makes.
	lines int
}

func (o workspaceObjects) show(t *testing.T, m *Mock, ws string) string {
	t.Helper()

	got, err := o.read(context.Background(), m, ws)
	requireNoError(t, err)

	return strings.Join(got, "\n")
}

// checkWorkspaceObjects checks that the objects belong to one workspace, are
// the same after a restore, and go with their workspace.
func checkWorkspaceObjects(t *testing.T, o workspaceObjects) {
	t.Helper()

	ctx := context.Background()
	m := newTestMock()
	one, two := newWorkspace(t, m, "ws-one").WorkspaceID, newWorkspace(t, m, "ws-two").WorkspaceID
	empty := o.show(t, m, two)

	requireNoError(t, o.add(ctx, m, one, 1))
	requireNoError(t, o.add(ctx, m, one, 2))

	want := o.show(t, m, one)
	if want == empty {
		t.Fatalf("the workspace has nothing after two adds: %s", want)
	}

	assertEqual(t, empty, o.show(t, m, two))
	assertEqual(t, empty, o.show(t, m, ""))

	_, err := o.read(ctx, m, "1")
	assertEqual(t, true, errors.IsNotFound(err))
	assertEqual(t, true, errors.IsNotFound(o.add(ctx, m, "1", 1)))

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	restored := newTestMock()
	requireNoError(t, restored.Restore(ctx, seg))
	assertEqual(t, want, o.show(t, restored, one))
	assertEqual(t, empty, o.show(t, restored, two))

	// The next object gets the id it would have got without the restore.
	requireNoError(t, o.add(ctx, m, one, 3))
	requireNoError(t, o.add(ctx, restored, one, 3))
	assertEqual(t, o.show(t, m, one), o.show(t, restored, one))

	requireNoError(t, m.DeleteWorkspace(ctx, "rg-1", "ws-one"))
	assertEqual(t, one, newWorkspace(t, m, "ws-one").WorkspaceID)
	assertEqual(t, empty, o.show(t, m, one))
}

// checkConcurrentObjects writes in two workspaces while snapshots are taken;
// run it with -race. Every object must be there at the end.
func checkConcurrentObjects(t *testing.T, o workspaceObjects) {
	t.Helper()

	const writes = 20

	ctx := context.Background()
	m, ids := newTestMock(), []string{}

	var wg sync.WaitGroup

	for _, name := range []string{"ws-one", "ws-two"} {
		ws := newWorkspace(t, m, name).WorkspaceID
		ids = append(ids, ws)

		for n := range writes {
			wg.Go(func() {
				if err := o.add(ctx, m, ws, n); err != nil {
					t.Errorf("add in %s: %v", name, err)
				}

				if _, err := o.read(ctx, m, ws); err != nil {
					t.Errorf("read in %s: %v", name, err)
				}

				if _, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true}); err != nil {
					t.Errorf("snapshot: %v", err)
				}
			})
		}
	}

	wg.Wait()

	for _, ws := range ids {
		got, err := o.read(ctx, m, ws)
		requireNoError(t, err)

		if len(got) != writes*o.lines {
			t.Errorf("workspace %s has %d lines after %d writes, want %d", ws, len(got), writes, writes*o.lines)
		}
	}
}

// each returns every value as text.
func each[V any](values []V) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		out = append(out, fmt.Sprintf("%+v", v))
	}

	return out
}
