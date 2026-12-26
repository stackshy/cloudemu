package resourcegroups

import (
	"context"
	"errors"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// memberFunc is a member whose Purge is the function.
type memberFunc func(context.Context, scope.Scope) error

func (memberFunc) Holds(context.Context, scope.Scope) (string, error) { return "", nil }

func (f memberFunc) Purge(ctx context.Context, in scope.Scope) error { return f(ctx, in) }

func setMembers(m *Mock, members ...memberFunc) {
	r := containers.NewRegistry(containers.Cascade)
	for _, mb := range members {
		r.Register(mb)
	}

	m.SetMembers(r)
}

// TestBlockedMemberSeesDeleting: the group is Deleting while a member runs, and
// neither a write nor a second delete gets in.
func TestBlockedMemberSeesDeleting(t *testing.T) {
	m := New(nil)
	m.Put("sub", "rg", map[string]any{"location": "eastus"})

	entered, release := make(chan struct{}), make(chan struct{})

	setMembers(m, func(context.Context, scope.Scope) error {
		close(entered)
		<-release

		return nil
	})

	done := make(chan error, 1)

	go func() {
		_, err := m.DeleteResourceGroup(context.Background(), "sub", "rg")
		done <- err
	}()

	<-entered

	in := scope.Scope{Subscription: "SUB", ResourceGroup: "RG"}
	if st, ok := m.State(t.Context(), in); !ok || st != scope.StateDeleting {
		t.Errorf("state during the delete = %s, %v; want DELETING", st, ok)
	}

	if g, _ := m.Get("sub", "rg"); g["properties"].(map[string]any)["provisioningState"] != "Deleting" {
		t.Errorf("group during the delete = %v, want provisioningState Deleting", g)
	}

	if _, err := m.UpdateResourceGroup(t.Context(), "sub", "rg", nil); cerrors.ReasonOf(err) != "ResourceGroupBeingDeleted" {
		t.Errorf("update during the delete = %v, want ResourceGroupBeingDeleted", err)
	}

	if _, err := m.DeleteResourceGroup(t.Context(), "sub", "rg"); cerrors.ReasonOf(err) != "ResourceGroupBeingDeleted" {
		t.Errorf("second delete = %v, want ResourceGroupBeingDeleted", err)
	}

	close(release)

	if err := <-done; err != nil {
		t.Fatal(err)
	}

	if _, ok := m.State(t.Context(), in); ok {
		t.Error("the group is still there after its delete")
	}
}

// TestRollbackOnMemberError: a resource that cannot be deleted leaves the group
// active, and the next delete works.
func TestRollbackOnMemberError(t *testing.T) {
	m := New(nil)
	m.Put("sub", "rg", map[string]any{"location": "eastus"})

	fail := errors.New("disk busy")
	later := 0

	setMembers(m,
		func(context.Context, scope.Scope) error { return fail },
		func(context.Context, scope.Scope) error { later++; return nil })

	if existed, err := m.DeleteResourceGroup(t.Context(), "sub", "rg"); err != nil || !existed {
		t.Fatalf("delete = %v, %v; want it accepted", existed, err)
	}

	if f := m.takeFailure("sub", "rg"); f == nil || f.Reason != reasonDeletionBlocked {
		t.Errorf("failure = %+v, want %s", f, reasonDeletionBlocked)
	}

	if st, ok := m.State(t.Context(), scope.Scope{Subscription: "sub", ResourceGroup: "rg"}); !ok || st != scope.StateActive {
		t.Errorf("state after a failed delete = %s, %v; want ACTIVE", st, ok)
	}

	if _, err := m.UpdateResourceGroup(t.Context(), "sub", "rg", map[string]any{"tags": map[string]any{"a": "1"}}); err != nil {
		t.Errorf("update after the rollback: %v", err)
	}

	fail = nil

	if _, err := m.DeleteResourceGroup(t.Context(), "sub", "rg"); err != nil || m.Exists("sub", "rg") || later != 2 {
		t.Errorf("second delete = %v, group exists %v, later member ran %d times", err, m.Exists("sub", "rg"), later)
	}
}
