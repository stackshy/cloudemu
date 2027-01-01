package appconfiguration

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/appconfiguration/driver"
)

// TestDeleteKeepsTheFirstDeletedStore deletes two live stores with one name, as
// state saved by an older version can hold them.
func TestDeleteKeepsTheFirstDeletedStore(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())
	in := &driver.Input{Location: "eastus", Sku: &driver.Sku{Name: "standard"}}

	first, _, err := m.CreateOrUpdate(ctx, "sub-a", "rg", "shared", in)
	if err != nil {
		t.Fatal(err)
	}

	second := clone(&first)
	second.Subscription = "sub-b"
	m.store.Set(key("sub-b", "rg", "shared"), &second)

	for _, sub := range []string{"sub-a", "sub-b"} {
		if _, err := m.Delete(ctx, sub, "rg", "shared"); err != nil {
			t.Fatal(err)
		}
	}

	if got, err := m.GetDeleted(ctx, "sub-a", "eastus", "shared"); err != nil || got.Subscription != "sub-a" {
		t.Errorf("deleted store = %+v, %v; want that of sub-a", got, err)
	}
}

func TestCreateChecksTheName(t *testing.T) {
	m := New(config.NewOptions())
	in := &driver.Input{Location: "eastus", Sku: &driver.Sku{Name: "standard"}}

	for _, name := range []string{"ab---cd", "abc", "-store", "my_store"} {
		if _, _, err := m.CreateOrUpdate(context.Background(), "sub", "rg", name, in); cerrors.GetCode(err) != cerrors.InvalidArgument {
			t.Errorf("create %q = %v, want InvalidArgument", name, err)
		}
	}
}
