package appconfiguration

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/appconfiguration/driver"
)

// The same recovery twice keeps the settings, and neither brings the managed
// identity back.
func TestRecoverTwice(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())

	create := &driver.Input{
		Location: "eastus",
		Sku:      &driver.Sku{Name: "standard"},
		Tags:     map[string]string{"env": "dev"},
		Identity: &driver.Identity{Type: "SystemAssigned"},
	}
	if _, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "store1", create); err != nil {
		t.Fatalf("create: %v", err)
	}

	if _, err := m.Delete(ctx, "sub", "rg", "store1"); err != nil {
		t.Fatalf("delete: %v", err)
	}

	recovery := &driver.Input{Location: "eastus", Sku: &driver.Sku{Name: "standard"}, CreateMode: "Recover"}

	for i := range 2 {
		got, _, err := m.CreateOrUpdate(ctx, "sub", "rg", "store1", recovery)
		if err != nil {
			t.Fatalf("recover %d: %v", i, err)
		}

		if got.Tags["env"] != "dev" {
			t.Errorf("recover %d: tags = %v", i, got.Tags)
		}

		if got.Identity != nil {
			t.Errorf("recover %d: identity = %+v, want none", i, got.Identity)
		}
	}
}
