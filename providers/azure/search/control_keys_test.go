package search

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/azuresearch/driver"
)

func TestRegenerateAdminKeyRejectsUnknownKind(t *testing.T) {
	ctx := context.Background()
	m := newSnapshotTestMock()

	if _, err := m.CreateService(ctx, driver.ServiceConfig{
		Name: "srch", ResourceGroup: "rg", Location: "eastus",
	}); err != nil {
		t.Fatalf("create service: %v", err)
	}

	orig, err := m.ListAdminKeys(ctx, "rg", "srch")
	if err != nil {
		t.Fatalf("list admin keys: %v", err)
	}

	for _, kind := range []string{"bogus", ""} {
		if _, err := m.RegenerateAdminKey(ctx, "rg", "srch", kind); !errors.IsInvalidArgument(err) {
			t.Errorf("RegenerateAdminKey(%q): got err %v, want InvalidArgument", kind, err)
		}

		after, err := m.ListAdminKeys(ctx, "rg", "srch")
		if err != nil {
			t.Fatalf("list admin keys after %q: %v", kind, err)
		}

		if after.Primary != orig.Primary || after.Secondary != orig.Secondary {
			t.Fatalf("keys mutated after invalid kind %q: got %+v, want %+v", kind, after, orig)
		}
	}
}

func TestRegenerateAdminKeyCaseInsensitive(t *testing.T) {
	ctx := context.Background()
	m := newSnapshotTestMock()

	if _, err := m.CreateService(ctx, driver.ServiceConfig{
		Name: "srch", ResourceGroup: "rg", Location: "eastus",
	}); err != nil {
		t.Fatalf("create service: %v", err)
	}

	orig, err := m.ListAdminKeys(ctx, "rg", "srch")
	if err != nil {
		t.Fatalf("list admin keys: %v", err)
	}

	afterPrimary, err := m.RegenerateAdminKey(ctx, "rg", "srch", "PRIMARY")
	if err != nil {
		t.Fatalf("regenerate PRIMARY: %v", err)
	}

	if afterPrimary.Primary == orig.Primary {
		t.Error("PRIMARY regeneration did not change primary key")
	}

	if afterPrimary.Secondary != orig.Secondary {
		t.Error("PRIMARY regeneration changed secondary key")
	}

	afterSecondary, err := m.RegenerateAdminKey(ctx, "rg", "srch", "Secondary")
	if err != nil {
		t.Fatalf("regenerate Secondary: %v", err)
	}

	if afterSecondary.Secondary == orig.Secondary {
		t.Error("Secondary regeneration did not change secondary key")
	}

	if afterSecondary.Primary != afterPrimary.Primary {
		t.Error("Secondary regeneration changed primary key")
	}
}
