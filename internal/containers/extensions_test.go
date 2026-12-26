package containers

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// extensions records the ids it is told to purge.
type extensions struct {
	purged []string
	err    error
}

func (e *extensions) PurgeTree(_ context.Context, id string) error {
	e.purged = append(e.purged, id)

	return e.err
}

func (*extensions) MoveTree(context.Context, scope.Move) error { return nil }

func newReporter(e *extensions) (*Registry, Extensions) {
	r := NewRegistry(Cascade)
	r.Register(e)

	rep := &Reporter{}
	rep.ReportTo(r, "default")

	return r, rep.Extensions()
}

const serverID = "/subscriptions/s/resourceGroups/rg/providers/Microsoft.Sql/servers/srv"

func TestDeletedBuildsTheID(t *testing.T) {
	failed := errors.New("in use")

	for name, tc := range map[string]struct {
		sub, rg string
		names   []string
		err     error
		want    []string
	}{
		"parent":            {"s", "rg", []string{"srv"}, nil, []string{serverID}},
		"child":             {"s", "rg", []string{"srv", "db"}, nil, []string{serverID + "/databases/db"}},
		"no subscription":   {"", "rg", []string{"srv"}, nil, []string{"/subscriptions/default/resourceGroups/rg/providers/Microsoft.Sql/servers/srv"}},
		"no resource group": {"s", "", []string{"srv"}, nil, nil},
		"failed delete":     {"s", "rg", []string{"srv"}, failed, nil},
	} {
		t.Run(name, func(t *testing.T) {
			e := &extensions{}
			_, rep := newReporter(e)

			rep.Deleted(t.Context(), &tc.err, tc.sub, tc.rg, "Microsoft.Sql/servers/databases", tc.names...)

			if !slices.Equal(e.purged, tc.want) {
				t.Errorf("purged %v, want %v", e.purged, tc.want)
			}
		})
	}
}

// A request names the subscription a record does not have.
func TestDeletedTakesTheSubscriptionOfTheRequest(t *testing.T) {
	e := &extensions{}
	_, rep := newReporter(e)

	rep.Deleted(scope.WithSubscription(t.Context(), "s"), nil, "", "rg", "Microsoft.Sql/servers", "srv")

	if !slices.Equal(e.purged, []string{serverID}) {
		t.Errorf("purged %v", e.purged)
	}
}

// The purge calls other services, so it waits for the end of the call.
func TestDeletedRunsAfterTheBoundary(t *testing.T) {
	e := &extensions{}
	_, rep := newReporter(e)

	ctx, done := lifecycle.Boundary(t.Context())
	rep.DeletedID(ctx, nil, serverID)

	if len(e.purged) != 0 {
		t.Errorf("purged %v before the call returned", e.purged)
	}

	done()

	if !slices.Equal(e.purged, []string{serverID}) {
		t.Errorf("purged %v after the call", e.purged)
	}
}

// Deleting a container purges the extensions while the container is still
// Deleting, so it can't take those of a new container of the same name.
func TestDeletePurgesExtensionsBeforeTheContainerIsGone(t *testing.T) {
	in := scope.Scope{Subscription: "s", ResourceGroup: "rg"}

	for name, tc := range map[string]struct {
		err  error
		want []string
	}{
		"deleted":     {nil, []string{serverID, "/subscriptions/s/resourceGroups/rg"}},
		"rolled back": {errors.New("in use"), []string{serverID}},
	} {
		t.Run(name, func(t *testing.T) {
			e := &extensions{}
			r, rep := newReporter(e)
			r.Register(&member{purge: func(ctx context.Context, _ scope.Scope) error {
				rep.DeletedID(ctx, nil, serverID)

				return tc.err
			}})

			var atDeleted []string

			err := r.Delete(t.Context(), in, func(st scope.State) error {
				if st == scope.StateDeleted || st == scope.StateActive {
					atDeleted = slices.Clone(e.purged)
				}

				return nil
			})
			if !errors.Is(err, tc.err) || !slices.Equal(atDeleted, tc.want) {
				t.Errorf("err = %v, purged %v, want %v", err, atDeleted, tc.want)
			}
		})
	}
}

func TestPurgeExtensionsRunsEveryMember(t *testing.T) {
	broken, last := &extensions{err: errors.New("broken")}, &extensions{}
	r := NewRegistry(Cascade)
	r.Register(broken)
	r.Register(last)

	if err := r.PurgeExtensions(t.Context(), serverID); !errors.Is(err, broken.err) {
		t.Errorf("err = %v, want %v", err, broken.err)
	}

	if err := r.PurgeExtensions(t.Context(), "/"); err != nil {
		t.Errorf("purge of no id: %v", err)
	}

	if !slices.Equal(last.purged, []string{serverID}) {
		t.Errorf("the member after the broken one purged %v", last.purged)
	}
}
