package drivertest

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// OperationsProvider builds a provider that records the operations its calls
// return in ops. start makes one call and returns the operation and its name,
// get is the provider's GetOperation.
type OperationsProvider[Op any] func(o *config.Options, ops opdriver.Store) (
	start func(ctx context.Context) (*Op, string, error), get func(ctx context.Context, name string) (*Op, error),
)

// RunSharedOperations checks a provider that keeps its operations in the
// registry: a new provider on the restored registry answers the operation as
// the call returned it, and neither another service's operation nor an
// unknown name is found.
func RunSharedOperations[Op any](t *testing.T, build OperationsProvider[Op]) {
	t.Helper()

	ctx := t.Context()
	o := config.NewOptions(config.WithClock(config.NewFakeClock(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))))

	src := operations.New(o.Clock, operations.Limits{})
	start, _ := build(o, src)

	want, name, err := start(ctx)
	if err != nil || name == "" {
		t.Fatalf("start = %q, %v", name, err)
	}

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := operations.New(o.Clock, operations.Limits{})
	if err := dst.Restore(ctx, seg); err != nil {
		t.Fatal(err)
	}

	_, get := build(o, dst)

	if got, err := get(ctx, name); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("GetOperation after restore = %+v, %v; want %+v", got, err, want)
	}

	const other = "projects/p/locations/l/operations/other"
	if _, err := dst.Record(opdriver.Start{Name: other, Kind: opdriver.KindLRO, Service: "other"}); err != nil {
		t.Fatal(err)
	}

	for _, foreign := range []string{other, "projects/p/locations/l/operations/unknown"} {
		if got, err := get(ctx, foreign); !cerrors.IsNotFound(err) {
			t.Errorf("GetOperation(%s) = %+v, %v; want not found", foreign, got, err)
		}
	}
}
