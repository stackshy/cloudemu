package appconfiguration_test

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/appconfiguration/driver"
)

// TestStoreNameIsGlobal: the name is part of the endpoint, so a second
// subscription cannot take it, whether the store is live or deleted.
func TestStoreNameIsGlobal(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	if _, _, err := m.CreateOrUpdate(ctx, "sub-a", "rg", "shared", standardInput()); err != nil {
		t.Fatal(err)
	}

	if _, _, err := m.CreateOrUpdate(ctx, "sub-b", "rg", "Shared", standardInput()); !cerrors.IsAlreadyExists(err) {
		t.Errorf("create with the name of a live store: %v, want AlreadyExists", err)
	}

	if _, err := m.Delete(ctx, "sub-a", "rg", "shared"); err != nil {
		t.Fatal(err)
	}

	if _, _, err := m.CreateOrUpdate(ctx, "sub-b", "rg", "shared", standardInput()); !cerrors.IsAlreadyExists(err) {
		t.Errorf("create with the name of a deleted store: %v, want AlreadyExists", err)
	}

	if _, err := m.GetDeleted(ctx, "sub-a", "eastus", "shared"); err != nil {
		t.Errorf("the deleted store of sub-a: %v", err)
	}

	if got, err := m.CheckName(ctx, "ab---cd"); err != nil || got.Available {
		t.Errorf("three hyphens in a row: %+v, %v; want unavailable", got, err)
	}
}

// TestSoftDeleteAfterUpgrade deletes a store that was created in the free tier,
// which has no retention, and then moved to the standard one.
func TestSoftDeleteAfterUpgrade(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	in := standardInput()
	in.Sku = &driver.Sku{Name: "free"}

	made, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "grown", in)
	if err != nil {
		t.Fatal(err)
	}

	// A PATCH sends back what the store reported.
	up := standardInput()
	up.SoftDeleteRetentionInDays = made.SoftDeleteRetentionInDays

	got, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "grown", up)
	if err != nil {
		t.Fatal(err)
	}

	if got.SoftDeleteRetentionInDays == nil || *got.SoftDeleteRetentionInDays != 7 {
		t.Errorf("retention after the upgrade = %v, want 7", got.SoftDeleteRetentionInDays)
	}

	if _, err := m.Delete(ctx, "sub", "rg", "grown"); err != nil {
		t.Fatal(err)
	}

	if _, err := m.GetDeleted(ctx, "sub", "eastus", "grown"); err != nil {
		t.Errorf("the deleted store: %v", err)
	}
}
