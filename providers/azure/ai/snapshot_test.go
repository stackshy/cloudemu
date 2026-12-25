package ai

import (
	"bytes"
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/azureai/driver"
	"github.com/stackshy/cloudemu/v2/services/azureidentity"
)

func newSnapshotTestMock() *Mock {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("eastus"), config.WithAccountID("sub-1"))

	return New(opts)
}

// TestSnapshotRoundTripAI proves a snapshot/restore cycle reinstates the mock's
// state under the original identities: a Cognitive Services account created
// before the snapshot is readable from a fresh mock after restore, and
// re-snapshotting yields byte-identical JSON, so every store round-trips.
func TestSnapshotRoundTripAI(t *testing.T) {
	ctx := context.Background()
	src := newSnapshotTestMock()

	acct, err := src.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-1", ResourceGroup: "rg-1", Location: "eastus", Kind: "OpenAI",
	})
	if err != nil {
		t.Fatalf("create account: %v", err)
	}

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := newSnapshotTestMock()
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got, err := dst.GetAccount(ctx, "rg-1", "acct-1")
	if err != nil {
		t.Fatalf("get restored account: %v", err)
	}

	if got.ID != acct.ID {
		t.Fatalf("restored account ID = %q, want %q", got.ID, acct.ID)
	}

	reSnap, err := snapshottest.Take(ctx, dst, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("re-snapshot: %v", err)
	}

	if !bytes.Equal(raw.State, reSnap.State) {
		t.Fatalf("re-snapshot differs from original snapshot; a store did not round-trip")
	}
}

// TestSnapshotKeepsAccountIdentity covers the managed identity of an account
// through a tags-only update, a snapshot and its removal.
func TestSnapshotKeepsAccountIdentity(t *testing.T) {
	ctx := context.Background()
	src := newSnapshotTestMock()

	created, err := src.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-1", ResourceGroup: "rg-1", Location: "eastus",
		Identity: &azureidentity.Identity{Type: "SystemAssigned"},
	})
	if err != nil {
		t.Fatalf("create account: %v", err)
	}

	if created.Identity == nil || created.Identity.PrincipalID == "" {
		t.Fatalf("identity = %+v, want a principal id", created.Identity)
	}

	if _, err = src.UpdateAccount(ctx, "rg-1", "acct-1", driver.AccountUpdate{Tags: &map[string]string{"k": "v"}}); err != nil {
		t.Fatalf("update tags: %v", err)
	}

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := newSnapshotTestMock()
	if err = dst.Restore(ctx, raw); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got, err := dst.GetAccount(ctx, "rg-1", "acct-1")
	if err != nil {
		t.Fatalf("get restored account: %v", err)
	}

	if !reflect.DeepEqual(got.Identity, created.Identity) {
		t.Fatalf("restored identity = %+v, want %+v", got.Identity, created.Identity)
	}

	got, err = dst.UpdateAccount(ctx, "rg-1", "acct-1", driver.AccountUpdate{Identity: &azureidentity.Identity{Type: "None"}})
	if err != nil {
		t.Fatalf("remove identity: %v", err)
	}

	if got.Identity != nil {
		t.Fatalf("identity after None = %+v, want nil", got.Identity)
	}
}
