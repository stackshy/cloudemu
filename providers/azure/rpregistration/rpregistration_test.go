package rpregistration

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/rpregistration/driver"
)

func TestFirstUseRegisters(t *testing.T) {
	m := New()

	if r, err := m.GetRegistration(t.Context(), "s", "Microsoft.Sql"); !cerrors.IsNotFound(err) {
		t.Fatalf("initial registration = %+v, %v, want NotFound", r, err)
	}

	if err := m.AdmitWrite("s", "Microsoft.Sql", driver.StateNotRegistered); err != nil {
		t.Fatal(err)
	}

	if r, err := m.GetRegistration(t.Context(), "s", "microsoft.sql"); err != nil || r.State != driver.StateRegistered || r.Explicit {
		t.Fatalf("registration after first use = %+v, %v, want Registered", r, err)
	}
}

func TestUnregisterBlocksWrites(t *testing.T) {
	m := New()
	_, _ = m.UnregisterProvider(t.Context(), "s", "Microsoft.Storage", false)

	if err := m.AdmitWrite("s", "Microsoft.Storage", driver.StateRegistered); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("err = %v, want FailedPrecondition", err)
	}

	if err := m.AdmitWrite("other", "Microsoft.Storage", driver.StateRegistered); err != nil {
		t.Fatalf("another subscription is unaffected: %v", err)
	}

	if r, err := m.RegisterProvider(t.Context(), "s", "Microsoft.Storage"); err != nil || r.State != driver.StateRegistered {
		t.Fatalf("register = %+v, %v", r, err)
	}

	if err := m.AdmitWrite("s", "Microsoft.Storage", driver.StateRegistered); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	m := New()
	_, _ = m.UnregisterProvider(t.Context(), "s", "Microsoft.Storage", false)

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	r := New()
	if err := r.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	if err := r.AdmitWrite("s", "Microsoft.Storage", driver.StateRegistered); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("restored state lost: %v", err)
	}
}

func TestUnregisterRefusedWhileInUse(t *testing.T) {
	m := New()

	if _, err := m.UnregisterProvider(t.Context(), "s", "Microsoft.Storage", true); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("err = %v, want FailedPrecondition", err)
	}

	if r, err := m.GetRegistration(t.Context(), "s", "Microsoft.Storage"); !cerrors.IsNotFound(err) {
		t.Fatalf("registration = %+v, %v, want none stored", r, err)
	}
}

// TestListRegistrations lists only the subscription's own changed namespaces.
func TestListRegistrations(t *testing.T) {
	m := New()
	m.RegisterForDeployment("s", "Microsoft.Web")
	_, _ = m.UnregisterProvider(t.Context(), "S", "microsoft.Cache", false)
	_, _ = m.RegisterProvider(t.Context(), "s1", "Microsoft.Sql")

	got, err := m.ListRegistrations(t.Context(), "s")
	if err != nil || len(got) != 2 || got[0].State != driver.StateUnregistered || got[1].Namespace != "Microsoft.Web" {
		t.Fatalf("ListRegistrations = %+v, %v", got, err)
	}
}
