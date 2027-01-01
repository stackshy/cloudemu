package blobstorage

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestMoveStorageAccountKeepsData: a move re-records the owning subscription
// and group, the account's data stays, and a purge of the old group no longer
// reaches it.
func TestMoveStorageAccountKeepsData(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	mustCreateAccount(t, m, "mover1", "sub", "src")
	mustPutContainerBlob(t, m, "mover1/ctr", "x")
	m.SetBucketAttributes("mover1", driver.AccountAttributes{Kind: "StorageV2", ResourceGroup: "src"})

	if err := m.MoveStorageAccount(ctx, "mover1", "sub2", "dst"); err != nil {
		t.Fatalf("MoveStorageAccount: %v", err)
	}

	ref, err := m.GetStorageAccount(ctx, "mover1")
	if err != nil || ref.Subscription != "sub2" || ref.ResourceGroup != "dst" {
		t.Fatalf("after move: ref=%+v err=%v", ref, err)
	}

	attrs, err := m.BucketAttributes(ctx, "mover1")
	if err != nil || attrs.ResourceGroup != "dst" || attrs.Kind != "StorageV2" {
		t.Fatalf("after move: attrs=%+v err=%v", attrs, err)
	}

	if err := m.Purge(ctx, scope.Scope{Subscription: "sub", ResourceGroup: "src"}); err != nil {
		t.Fatalf("PurgeResourceGroup: %v", err)
	}

	if _, err := m.GetObject(ctx, "mover1/ctr", "x"); err != nil {
		t.Fatalf("purge of the old group reached the moved account: %v", err)
	}

	if err := m.MoveStorageAccount(ctx, "ghost", "sub", "dst"); !cerrors.IsNotFound(err) {
		t.Fatalf("move of a missing account: err=%v, want NotFound", err)
	}
}
