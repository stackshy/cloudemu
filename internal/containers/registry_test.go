package containers

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// owner keeps the state of one container.
type owner struct {
	mu    sync.Mutex
	state scope.State
	seen  []scope.State
}

func (o *owner) State(context.Context, scope.Scope) (scope.State, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()

	return o.state, o.state != scope.StateDeleted
}

func (o *owner) mark(st scope.State) error {
	o.mu.Lock()
	defer o.mu.Unlock()

	o.state = st
	o.seen = append(o.seen, st)

	return nil
}

type member struct {
	held    string
	phase   int
	purge   func(context.Context, scope.Scope) error
	orphans []string
}

func (m *member) Holds(context.Context, scope.Scope) (string, error) { return m.held, nil }

func (m *member) Purge(ctx context.Context, s scope.Scope) error { return m.purge(ctx, s) }

func (m *member) PurgePhase() int { return m.phase }

func (m *member) Orphans(context.Context, scope.Containers) []string { return m.orphans }

// TestDeleteAfterUnlock: a member may read the container, also from another
// goroutine, because no lock is held while it runs.
func TestDeleteAfterUnlock(t *testing.T) {
	o := &owner{state: scope.StateActive}
	r := NewRegistry(Cascade)
	r.Register(o)
	r.Register(&member{purge: func(ctx context.Context, s scope.Scope) error {
		var wg sync.WaitGroup

		for range 4 {
			wg.Go(func() {
				if st, _ := o.State(ctx, s); st != scope.StateDeleting {
					t.Errorf("a member sees %s, want DELETING", st)
				}

				r.Register(&member{})
			})
		}

		wg.Wait()

		return nil
	}})

	if err := r.Delete(t.Context(), scope.Scope{ResourceGroup: "rg"}, o.mark); err != nil {
		t.Fatal(err)
	}

	if want := []scope.State{scope.StateDeleting, scope.StateDeleted}; !slices.Equal(o.seen, want) {
		t.Errorf("states = %v, want %v", o.seen, want)
	}
}

func TestDeleteRunsPhasesInOrder(t *testing.T) {
	var log []string

	r := NewRegistry(Cascade)

	for _, p := range []int{scope.PurgePhaseNetwork, scope.PurgePhaseDefault, scope.PurgePhaseCompute, scope.PurgePhaseNetworkUsers} {
		r.Register(&member{phase: p, purge: func(context.Context, scope.Scope) error {
			log = append(log, map[int]string{
				scope.PurgePhaseCompute: "compute", scope.PurgePhaseDefault: "default",
				scope.PurgePhaseNetworkUsers: "users", scope.PurgePhaseNetwork: "network",
			}[p])

			return errors.New("busy " + log[len(log)-1])
		}})
	}

	o := &owner{state: scope.StateActive}

	err := r.Delete(t.Context(), scope.Scope{}, o.mark)
	if got := strings.Join(log, ","); got != "compute,default,users,network" {
		t.Errorf("order = %s", got)
	}

	if err == nil || !strings.Contains(err.Error(), "busy compute") || !strings.Contains(err.Error(), "busy network") {
		t.Errorf("err = %v, want every member's", err)
	}

	if o.state != scope.StateActive {
		t.Errorf("state after a failure = %s, want ACTIVE", o.state)
	}
}

func TestDeletePolicies(t *testing.T) {
	purged := false
	full := &member{held: "vm-1", purge: func(context.Context, scope.Scope) error { purged = true; return nil }}

	block := NewRegistry(BlockIfNonEmpty)
	block.Register(full)

	o := &owner{state: scope.StateActive}
	if err := block.Delete(t.Context(), scope.Scope{}, o.mark); !cerrors.IsFailedPrecondition(err) || o.state != scope.StateActive {
		t.Errorf("delete of a full container = %v, state %s; want it refused", err, o.state)
	}

	full.held = ""

	if err := block.Delete(t.Context(), scope.Scope{}, o.mark); err != nil || o.state != scope.StateDeleted {
		t.Errorf("delete of an empty container = %v, state %s", err, o.state)
	}

	soft := NewRegistry(SoftDelete)
	soft.Register(full)

	if err := soft.Delete(t.Context(), scope.Scope{}, o.mark); err != nil || o.state != scope.StateDeleteRequested {
		t.Errorf("soft delete = %v, state %s", err, o.state)
	}

	if purged {
		t.Error("only the cascade may purge")
	}

	refused := errors.New("no such container")
	if err := soft.Delete(t.Context(), scope.Scope{}, func(scope.State) error { return refused }); !errors.Is(err, refused) {
		t.Errorf("err = %v, want the owner's", err)
	}
}

func TestValidateReportsOrphans(t *testing.T) {
	r := NewRegistry(Cascade)
	r.Register(&member{orphans: []string{"vm-2", "vm-1"}})

	if err := r.Validate(t.Context()); err != nil {
		t.Errorf("validate without an owner = %v, want nil", err)
	}

	r.Register(&owner{state: scope.StateActive})
	r.Register(&member{orphans: []string{"disk-1"}})

	err := r.Validate(t.Context())
	if err == nil || !strings.HasSuffix(err.Error(), "disk-1, vm-1, vm-2") {
		t.Errorf("validate = %v, want the three orphans in order", err)
	}
}
