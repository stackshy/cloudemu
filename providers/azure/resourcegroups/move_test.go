package resourcegroups

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/resourcegroups/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// duringMove is a member whose resources move by calling move.
type duringMove struct {
	move func(ctx context.Context, mv scope.Move) error
}

func (duringMove) CheckMove(context.Context, scope.Move) error { return nil }

func (d duringMove) Move(ctx context.Context, mv scope.Move) error { return d.move(ctx, mv) }

const (
	movedID  = "/subscriptions/sub/resourceGroups/src/providers/Microsoft.Fake/things/a"
	targetID = "/subscriptions/sub/resourceGroups/dst"
)

// newMoveGroups returns a store with the groups src and dst whose resources move
// by calling move.
func newMoveGroups(t *testing.T, move func(m *Mock) error) *Mock {
	t.Helper()

	m := New(config.NewOptions())
	registry := containers.NewRegistry(containers.Cascade)
	registry.Register(duringMove{func(context.Context, scope.Move) error { return move(m) }})
	m.SetMembers(registry)

	for _, g := range []string{"src", "dst"} {
		m.Put("sub", g, map[string]any{"location": "eastus", "id": "/subscriptions/sub/resourceGroups/" + g})
	}

	return m
}

func stateOf(t *testing.T, m *Mock, group string) scope.State {
	t.Helper()

	st, ok := m.State(t.Context(), scope.Scope{Subscription: "sub", ResourceGroup: group})
	if !ok {
		t.Fatalf("group %s is gone", group)
	}

	return st
}

// TestMoveMarksBothGroupsBusy: while a resource moves, both groups read as moving
// and refuse writes, and the member may read the groups.
func TestMoveMarksBothGroupsBusy(t *testing.T) {
	calls := 0
	m := newMoveGroups(t, func(m *Mock) error {
		calls++

		for _, g := range []string{"src", "dst"} {
			if st := stateOf(t, m, g); st != scope.StateMoving {
				t.Errorf("state of %s during the move = %s, want %s", g, st, scope.StateMoving)
			}

			_, err := m.CreateOrUpdateResourceGroup(t.Context(), "sub", g, map[string]any{"location": "eastus"})
			if cerrors.ReasonOf(err) != driver.ReasonBeingMoved {
				t.Errorf("write to %s during the move = %v, want %s", g, err, driver.ReasonBeingMoved)
			}

			body, _ := m.Get("sub", g)
			if p, _ := body["properties"].(map[string]any); p["provisioningState"] != stateMoving {
				t.Errorf("body of %s during the move = %v", g, body)
			}
		}

		return nil
	})

	if err := m.Move(t.Context(), "sub", "src", targetID, []string{movedID}, true); err != nil || calls != 0 {
		t.Fatalf("validation = %v after %d moves, want nil and none", err, calls)
	}

	if err := m.Move(t.Context(), "sub", "src", targetID, []string{movedID}, false); err != nil || calls != 1 {
		t.Fatalf("move = %v after %d moves, want nil and one", err, calls)
	}

	for _, g := range []string{"src", "dst"} {
		if st := stateOf(t, m, g); st != scope.StateActive {
			t.Errorf("state of %s after the move = %s, want %s", g, st, scope.StateActive)
		}
	}
}

// TestMoveRestoresOnMemberError: a member that fails ends the move with its error
// and leaves both groups writable.
func TestMoveRestoresOnMemberError(t *testing.T) {
	m := newMoveGroups(t, func(*Mock) error { return cerrors.New(cerrors.Internal, "no space") })

	if err := m.Move(t.Context(), "sub", "src", targetID, []string{movedID}, false); cerrors.GetCode(err) != cerrors.Internal {
		t.Fatalf("move = %v, want the error of the member", err)
	}

	for _, g := range []string{"src", "dst"} {
		if _, err := m.UpdateResourceGroup(t.Context(), "sub", g, map[string]any{"tags": map[string]any{"a": "b"}}); err != nil {
			t.Errorf("write to %s after the failed move: %v", g, err)
		}
	}
}

// TestMoveIntoDeletingGroup: a group whose delete is running takes no resources.
func TestMoveIntoDeletingGroup(t *testing.T) {
	m := newMoveGroups(t, func(*Mock) error {
		t.Error("a resource moved")

		return nil
	})

	if err := m.mark(key("sub", "dst"), "dst", scope.StateDeleting); err != nil {
		t.Fatal(err)
	}

	err := m.Move(t.Context(), "sub", "src", targetID, []string{movedID}, false)
	if cerrors.ReasonOf(err) != driver.ReasonBeingDeleted {
		t.Errorf("move into a deleting group = %v, want %s", err, driver.ReasonBeingDeleted)
	}

	if st := stateOf(t, m, "src"); st != scope.StateActive {
		t.Errorf("state of the source = %s, want %s", st, scope.StateActive)
	}
}

// TestSecondMoveWaits: a second move of the same groups runs after the first, and a
// delete of another group does not wait.
func TestSecondMoveWaits(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	calls := 0
	m := newMoveGroups(t, func(*Mock) error {
		if calls++; calls == 1 {
			close(started)
			<-release
		}

		return nil
	})

	run := func(call func() error) chan error {
		done := make(chan error, 1)
		go func() { done <- call() }()

		return done
	}
	move := func() error { return m.Move(t.Context(), "sub", "src", targetID, []string{movedID}, false) }

	first := run(move)
	<-started

	m.Put("sub", "third", map[string]any{"location": "eastus"})

	second := run(move)
	deleted := run(func() error {
		_, err := m.DeleteResourceGroup(t.Context(), "sub", "third")
		return err
	})

	if err := <-deleted; err != nil {
		t.Fatalf("delete of a group the move does not use: %v", err)
	}

	select {
	case err := <-second:
		t.Fatalf("the second move ended (%v) during the first", err)
	case <-time.After(50 * time.Millisecond):
	}

	close(release)

	if err := <-first; err != nil {
		t.Fatal(err)
	}

	if err := <-second; err != nil {
		t.Fatal(err)
	}

	if existed, err := m.DeleteResourceGroup(t.Context(), "sub", "src"); err != nil || !existed {
		t.Errorf("delete after the moves = %v, %v", existed, err)
	}
}
