package gke

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*gkedriver.Operation, string, error), get func(context.Context, string) (*gkedriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*gkedriver.Operation, string, error) {
				_, op, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{Name: "c", Location: "us-central1"})
				if err != nil {
					return nil, "", err
				}

				return op, op.Name, nil
			}, func(ctx context.Context, name string) (*gkedriver.Operation, error) {
				return m.GetOperation(ctx, "us-central1", name)
			}
	})
}

// A refused cancellation must leave the shared record untouched, even when
// another service reads it without GKE's transient status.
func TestRefusedCancelPreservesSharedRecord(t *testing.T) {
	const location = "us-central1"
	ctx := t.Context()
	m, clock, store := newAsyncMock()

	_, create, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{Name: "prod", Location: location})
	requireNoError(t, err)

	upgrade, err := m.UpdateNodePool(ctx, location, "prod", "default-pool", &gkedriver.UpdateNodePoolInput{NodeVersion: "-"})
	requireNoError(t, err)

	check := func(loc, name string, want cerrors.Code) {
		t.Helper()

		err := m.CancelOperation(ctx, loc, name)
		if cerrors.GetCode(err) != want {
			t.Fatalf("CancelOperation(%q, %q) = %v, want %v", loc, name, err, want)
		}

		rec, err := store.GetOperation(ctx, name)
		requireNoError(t, err)
		if rec.Canceled {
			t.Fatalf("refused cancel marked %q canceled in the shared store", name)
		}
	}

	check(location, create.Name, cerrors.FailedPrecondition)
	check("europe-west1", upgrade.Name, cerrors.NotFound)
	clock.Advance(time.Minute)
	check(location, upgrade.Name, cerrors.FailedPrecondition)
}

// The shared store and the GKE driver must agree when an upgrade ends.
func TestCancelSettledUpgradeThroughStore(t *testing.T) {
	const location = "us-central1"
	ctx := t.Context()
	m, clock, store := newAsyncMock()

	_, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{Name: "prod", Location: location})
	requireNoError(t, err)

	upgrade, err := m.UpdateNodePool(ctx, location, "prod", "default-pool", &gkedriver.UpdateNodePoolInput{NodeVersion: "-"})
	requireNoError(t, err)

	clock.Advance(time.Minute)
	rec, err := store.CancelOperation(ctx, upgrade.Name)
	requireNoError(t, err)
	if !rec.Done || rec.Canceled {
		t.Errorf("cancel after settle = done %t, canceled %t", rec.Done, rec.Canceled)
	}

	got, err := m.GetOperation(ctx, location, upgrade.Name)
	requireNoError(t, err)
	if got.Status != opStatusDone || got.ErrorCode != 0 {
		t.Fatalf("GKE after cancel = %+v, want a successful upgrade", got)
	}
}
