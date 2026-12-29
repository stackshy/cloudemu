package search

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/azureidentity"
	"github.com/stackshy/cloudemu/v2/services/azuresearch/driver"
)

func TestServiceIdentityAndDisableLocalAuth(t *testing.T) {
	ctx := context.Background()
	m := newSnapshotTestMock()

	created, err := m.CreateService(ctx, driver.ServiceConfig{
		Name:          "srch-id",
		ResourceGroup: "rg1",
		Location:      "eastus",
		Identity:      &azureidentity.Identity{Type: "SystemAssigned"},
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	if created.Identity == nil || created.Identity.PrincipalID == "" || created.Identity.TenantID == "" {
		t.Fatalf("expected resolved system-assigned identity, got %+v", created.Identity)
	}

	if created.DisableLocalAuth {
		t.Error("disableLocalAuth should default to false")
	}

	disable := true

	updated, err := m.CreateService(ctx, driver.ServiceConfig{
		Name:             "srch-id",
		ResourceGroup:    "rg1",
		Location:         "eastus",
		DisableLocalAuth: &disable,
	})
	if err != nil {
		t.Fatalf("update CreateService: %v", err)
	}

	if !updated.DisableLocalAuth {
		t.Error("disableLocalAuth did not persist as true")
	}

	if updated.Identity == nil || updated.Identity.PrincipalID != created.Identity.PrincipalID {
		t.Errorf("identity drifted across update: got %+v, want %+v", updated.Identity, created.Identity)
	}
}

func TestServiceGlobalNameUniqueness(t *testing.T) {
	ctx := context.Background()
	m := newSnapshotTestMock()

	if _, err := m.CreateService(ctx, driver.ServiceConfig{
		Name: "shared-name", ResourceGroup: "rg1", Location: "eastus",
	}); err != nil {
		t.Fatalf("first create: %v", err)
	}

	if _, err := m.CreateService(ctx, driver.ServiceConfig{
		Name: "shared-name", ResourceGroup: "rg2", Location: "eastus",
	}); !errors.IsAlreadyExists(err) {
		t.Fatalf("duplicate name across RGs: got err %v, want AlreadyExists", err)
	}
}

func TestServiceValidationAndImmutableLocation(t *testing.T) {
	ctx := context.Background()
	m := newSnapshotTestMock()

	invalid := []driver.ServiceConfig{
		{Name: "a", ResourceGroup: "rg1", Location: "eastus"},
		{Name: "BadUpper", ResourceGroup: "rg1", Location: "eastus"},
		{Name: "bad--name", ResourceGroup: "rg1", Location: "eastus"},
		{Name: "1startsdigit", ResourceGroup: "rg1", Location: "eastus"},
		{Name: "ends-hyphen-", ResourceGroup: "rg1", Location: "eastus"},
		{Name: "validname", ResourceGroup: "rg1", Location: "eastus", SKUName: "platinum"},
		{Name: "validname", ResourceGroup: "rg1", Location: "eastus", HostingMode: "turbo"},
		{Name: "validname", ResourceGroup: "rg1", Location: "eastus", ReplicaCount: 13},
		{Name: "validname", ResourceGroup: "rg1", Location: "eastus", PartitionCount: 5},
	}

	for _, cfg := range invalid {
		if _, err := m.CreateService(ctx, cfg); !errors.IsInvalidArgument(err) {
			t.Errorf("CreateService(%+v): got err %v, want InvalidArgument", cfg, err)
		}
	}

	if _, err := m.CreateService(ctx, driver.ServiceConfig{
		Name: "loc-svc", ResourceGroup: "rg1", Location: "eastus",
	}); err != nil {
		t.Fatalf("initial create: %v", err)
	}

	if _, err := m.CreateService(ctx, driver.ServiceConfig{
		Name: "loc-svc", ResourceGroup: "rg1", Location: "westus",
	}); !errors.IsInvalidArgument(err) {
		t.Fatalf("location change: got err %v, want InvalidArgument", err)
	}
}
