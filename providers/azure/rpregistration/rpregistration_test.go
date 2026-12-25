package rpregistration

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

func TestFirstUseRegisters(t *testing.T) {
	m := New()

	if got := m.State("s", "Microsoft.Sql", StateNotRegistered); got != StateNotRegistered {
		t.Fatalf("initial state = %s", got)
	}

	if err := m.AdmitWrite("s", "Microsoft.Sql", StateNotRegistered); err != nil {
		t.Fatal(err)
	}

	if got := m.State("s", "microsoft.sql", StateNotRegistered); got != StateRegistered {
		t.Fatalf("state after first use = %s, want Registered", got)
	}
}

func TestUnregisterBlocksWrites(t *testing.T) {
	m := New()
	_ = m.Unregister("s", "Microsoft.Storage", false)

	if err := m.AdmitWrite("s", "Microsoft.Storage", StateRegistered); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("err = %v, want FailedPrecondition", err)
	}

	if err := m.AdmitWrite("other", "Microsoft.Storage", StateRegistered); err != nil {
		t.Fatalf("another subscription is unaffected: %v", err)
	}

	m.Register("s", "Microsoft.Storage")

	if err := m.AdmitWrite("s", "Microsoft.Storage", StateRegistered); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	m := New()
	_ = m.Unregister("s", "Microsoft.Storage", false)

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	r := New()
	if err := r.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	if err := r.AdmitWrite("s", "Microsoft.Storage", StateRegistered); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("restored state lost: %v", err)
	}
}

func TestUnregisterRefusedWhileInUse(t *testing.T) {
	m := New()

	if err := m.Unregister("s", "Microsoft.Storage", true); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("err = %v, want FailedPrecondition", err)
	}

	if got := m.State("s", "Microsoft.Storage", StateRegistered); got != StateRegistered {
		t.Fatalf("state = %s, want unchanged Registered", got)
	}
}
