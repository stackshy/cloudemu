package search

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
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

	// PATCH must preserve disableLocalAuth and identity when omitted, and update both when provided.
	patchedTags, err := m.PatchService(ctx, "rg1", "srch-id", driver.ServiceUpdate{Tags: map[string]string{"env": "prod"}})
	if err != nil {
		t.Fatalf("PatchService tags: %v", err)
	}

	if !patchedTags.DisableLocalAuth || patchedTags.Identity == nil ||
		patchedTags.Identity.PrincipalID != created.Identity.PrincipalID {
		t.Errorf("PATCH tags dropped disableLocalAuth or identity: %+v", patchedTags)
	}

	enable := false

	patchedAuth, err := m.PatchService(ctx, "rg1", "srch-id", driver.ServiceUpdate{DisableLocalAuth: &enable})
	if err != nil {
		t.Fatalf("PatchService disableLocalAuth: %v", err)
	}

	if patchedAuth.DisableLocalAuth {
		t.Error("PATCH disableLocalAuth=false did not persist")
	}

	// Legacy UpdateService preserves disableLocalAuth and identity.
	retagged, err := m.UpdateService(ctx, "rg1", "srch-id", 1, 1, map[string]string{"tier": "dev"})
	if err != nil {
		t.Fatalf("UpdateService: %v", err)
	}

	if retagged.Identity == nil || retagged.Identity.PrincipalID != created.Identity.PrincipalID {
		t.Errorf("UpdateService dropped identity: %+v", retagged.Identity)
	}

	patchedID, err := m.PatchService(ctx, "rg1", "srch-id", driver.ServiceUpdate{
		Identity: &azureidentity.Identity{Type: "None"},
	})
	if err != nil {
		t.Fatalf("PatchService identity: %v", err)
	}

	if patchedID.Identity != nil {
		t.Errorf("PATCH identity=None should clear identity, got %+v", patchedID.Identity)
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

func TestServiceGlobalNameUniquenessConcurrent(t *testing.T) {
	ctx := context.Background()

	const (
		rounds     = 50
		goroutines = 8
	)

	for r := range rounds {
		m := newSnapshotTestMock()
		name := fmt.Sprintf("race-svc-%d", r)

		var (
			wg      sync.WaitGroup
			created atomic.Int32
			dups    atomic.Int32
			other   atomic.Int32
		)

		start := make(chan struct{})

		for g := range goroutines {
			wg.Add(1)

			go func(idx int) {
				defer wg.Done()

				<-start

				_, err := m.CreateService(ctx, driver.ServiceConfig{
					Name:          name,
					ResourceGroup: fmt.Sprintf("rg-%d", idx),
					Location:      "eastus",
				})

				switch {
				case err == nil:
					created.Add(1)
				case errors.IsAlreadyExists(err):
					dups.Add(1)
				default:
					other.Add(1)
				}
			}(g)
		}

		close(start)
		wg.Wait()

		if created.Load() != 1 || dups.Load() != goroutines-1 || other.Load() != 0 {
			t.Fatalf("round %d: created=%d dups=%d other=%d, want 1/%d/0",
				r, created.Load(), dups.Load(), other.Load(), goroutines-1)
		}
	}
}

func TestServiceValidationAndImmutableLocation(t *testing.T) {
	ctx := context.Background()
	m := newSnapshotTestMock()

	invalid := []driver.ServiceConfig{
		{Name: "a", ResourceGroup: "rg1", Location: "eastus"},
		{Name: "a-b", ResourceGroup: "rg1", Location: "eastus"},
		{Name: "BadUpper", ResourceGroup: "rg1", Location: "eastus"},
		{Name: "bad--name", ResourceGroup: "rg1", Location: "eastus"},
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

	// Names may start with a digit, and "serverless" is a valid SKU.
	if _, err := m.CreateService(ctx, driver.ServiceConfig{
		Name: "1abc", ResourceGroup: "rg1", Location: "eastus", SKUName: "serverless",
	}); err != nil {
		t.Fatalf("valid digit-leading name with serverless SKU failed: %v", err)
	}

	if _, err := m.CreateService(ctx, driver.ServiceConfig{
		Name: "loc-svc", ResourceGroup: "rg1", Location: "East US",
	}); err != nil {
		t.Fatalf("initial create: %v", err)
	}

	// Normalized equivalent regions must be accepted.
	if _, err := m.CreateService(ctx, driver.ServiceConfig{
		Name: "loc-svc", ResourceGroup: "rg1", Location: "eastus",
	}); err != nil {
		t.Fatalf("normalized equivalent location failed: %v", err)
	}

	if _, err := m.CreateService(ctx, driver.ServiceConfig{
		Name: "loc-svc", ResourceGroup: "rg1", Location: "westus",
	}); !errors.IsFailedPrecondition(err) {
		t.Fatalf("location change: got err %v, want FailedPrecondition", err)
	}
}
