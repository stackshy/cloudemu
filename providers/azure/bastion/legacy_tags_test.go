package bastion

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/bastion/driver"
)

// A host stored before validation existed (a Standard host with no
// ipConfigurations) must still accept a tags-only write, while a write that
// changes a setting is validated.
func TestTagsOnlyUpdateOfLegacyHostSkipsRevalidation(t *testing.T) {
	m := New(config.NewOptions())
	ctx := context.Background()

	legacy := driver.BastionHost{Name: "b1", ResourceGroup: "rg", SKUName: skuStandard, ScaleUnits: 2, DNSName: "b1.bastion.azure.com"}
	m.hosts.Set(key("rg", "b1"), legacy)

	tagged := legacy
	tagged.Tags = map[string]string{"env": "dev"}

	got, _, err := m.CreateOrUpdateBastionHost(ctx, "rg", "b1", tagged)
	if err != nil {
		t.Fatalf("tags-only update: %v", err)
	}

	if got.Tags["env"] != "dev" {
		t.Errorf("tags = %v, want env=dev", got.Tags)
	}

	changed := tagged
	changed.ScaleUnits = 3

	_, _, err = m.CreateOrUpdateBastionHost(ctx, "rg", "b1", changed)
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("settings change without ipConfigurations err = %v, want InvalidArgument", err)
	}
}
