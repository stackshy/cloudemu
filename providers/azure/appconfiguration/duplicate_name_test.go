package appconfiguration

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/appconfiguration/driver"
)

// TestNameHasOneStore refuses a second store with a name, while the first is live
// and after its delete, so a delete never replaces another deleted store.
func TestNameHasOneStore(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())
	in := &driver.Input{Location: "eastus", Sku: &driver.Sku{Name: "standard"}}

	if _, _, err := m.CreateOrUpdate(ctx, "sub-a", "rg", "shared", in); err != nil {
		t.Fatal(err)
	}

	if _, _, err := m.CreateOrUpdate(ctx, "sub-b", "rg", "Shared", in); cerrors.GetCode(err) != cerrors.AlreadyExists {
		t.Errorf("create with a live name = %v, want AlreadyExists", err)
	}

	if _, err := m.Delete(ctx, "sub-a", "rg", "shared"); err != nil {
		t.Fatal(err)
	}

	if _, _, err := m.CreateOrUpdate(ctx, "sub-b", "rg", "shared", in); cerrors.GetCode(err) != cerrors.AlreadyExists {
		t.Errorf("create with a deleted name = %v, want AlreadyExists", err)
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
