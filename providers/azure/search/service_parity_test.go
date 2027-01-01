package search

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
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

func TestSkillsetSkillsRoundTripAndSnapshot(t *testing.T) {
	ctx := context.Background()
	src := newSnapshotTestMock()

	inputSkills := []map[string]any{
		{
			"@odata.type": "#Microsoft.Skills.Text.SplitSkill",
			"name":        "split",
			"inputs":      []any{map[string]any{"name": "text", "source": "/document/content"}},
		},
	}

	created, err := src.CreateOrUpdateSkillset(ctx, "svc-a", driver.Skillset{
		Name:        "enrich",
		Description: "test skillset",
		Skills:      inputSkills,
	})
	if err != nil {
		t.Fatalf("CreateOrUpdateSkillset: %v", err)
	}

	// Mutating the caller's slice/map must not corrupt stored state.
	inputSkills[0]["name"] = "mutated"
	inputSkills[0]["inputs"].([]any)[0].(map[string]any)["name"] = "mutated"

	want := []map[string]any{
		{
			"@odata.type": "#Microsoft.Skills.Text.SplitSkill",
			"name":        "split",
			"inputs":      []any{map[string]any{"name": "text", "source": "/document/content"}},
		},
	}

	if created.SkillCount != 1 || !reflect.DeepEqual(created.Skills, want) {
		t.Fatalf("created skillset mismatch: got %+v", created)
	}

	got, err := src.GetSkillset(ctx, "svc-a", "enrich")
	if err != nil || !reflect.DeepEqual(got.Skills, want) {
		t.Fatalf("GetSkillset mismatch: got %+v err=%v", got, err)
	}

	// Mutating the returned copy must not corrupt stored state.
	got.Skills[0]["name"] = "mutated-get"

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := newSnapshotTestMock()
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("restore: %v", err)
	}

	list, err := dst.ListSkillsets(ctx, "svc-a")
	if err != nil || len(list) != 1 || !reflect.DeepEqual(list[0].Skills, want) {
		t.Fatalf("restored ListSkillsets mismatch: got %+v err=%v", list, err)
	}
}

func TestSkillsetEmptySliceAndNestedTypedCopies(t *testing.T) {
	ctx := context.Background()
	m := newSnapshotTestMock()

	empty, err := m.CreateOrUpdateSkillset(ctx, "svc-a", driver.Skillset{
		Name:       "empty",
		Skills:     []map[string]any{},
		SkillCount: 3,
	})
	if err != nil || empty.SkillCount != 0 {
		t.Fatalf("explicit empty Skills should reset SkillCount to 0, got %+v err=%v", empty, err)
	}

	countOnly, err := m.CreateOrUpdateSkillset(ctx, "svc-a", driver.Skillset{
		Name:       "count-only",
		SkillCount: 3,
	})
	if err != nil || countOnly.SkillCount != 3 {
		t.Fatalf("nil Skills should preserve SkillCount=3, got %+v err=%v", countOnly, err)
	}

	inputs := []map[string]any{{"name": "text"}}
	tags := []string{"a"}
	skills := []map[string]any{{"name": "split", "inputs": inputs, "tags": tags}}

	created, err := m.CreateOrUpdateSkillset(ctx, "svc-a", driver.Skillset{Name: "nested", Skills: skills})
	if err != nil {
		t.Fatalf("CreateOrUpdateSkillset nested: %v", err)
	}

	inputs[0]["name"] = "mutated-in"
	tags[0] = "mutated-in"
	created.Skills[0]["inputs"].([]map[string]any)[0]["name"] = "mutated-created"
	created.Skills[0]["tags"].([]string)[0] = "mutated-created"

	got, err := m.GetSkillset(ctx, "svc-a", "nested")
	if err != nil {
		t.Fatalf("GetSkillset nested: %v", err)
	}

	if got.Skills[0]["inputs"].([]map[string]any)[0]["name"] != "text" || got.Skills[0]["tags"].([]string)[0] != "a" {
		t.Fatalf("stored nested values mutated after create: %+v", got.Skills)
	}

	got.Skills[0]["inputs"].([]map[string]any)[0]["name"] = "mutated-get"
	got.Skills[0]["tags"].([]string)[0] = "mutated-get"

	listed, err := m.ListSkillsets(ctx, "svc-a")
	if err != nil {
		t.Fatalf("ListSkillsets nested: %v", err)
	}

	var found *driver.Skillset

	for i := range listed {
		if listed[i].Name == "nested" {
			found = &listed[i]
		}
	}

	if found == nil || found.Skills[0]["inputs"].([]map[string]any)[0]["name"] != "text" ||
		found.Skills[0]["tags"].([]string)[0] != "a" {
		t.Fatalf("stored nested values mutated after get: %+v", found)
	}

	found.Skills[0]["inputs"].([]map[string]any)[0]["name"] = "mutated-list"
	found.Skills[0]["tags"].([]string)[0] = "mutated-list"

	final, err := m.GetSkillset(ctx, "svc-a", "nested")
	if err != nil || final.Skills[0]["inputs"].([]map[string]any)[0]["name"] != "text" ||
		final.Skills[0]["tags"].([]string)[0] != "a" {
		t.Fatalf("stored nested values mutated after list: %+v err=%v", final, err)
	}
}

func TestPrivateEndpointConnectionDescriptionAndSnapshot(t *testing.T) {
	ctx := context.Background()
	src := newSnapshotTestMock()

	if _, err := src.CreateService(ctx, driver.ServiceConfig{
		Name: "svc-pec", ResourceGroup: "rg1", Location: "eastus",
	}); err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	created, err := src.UpsertPrivateEndpointConnection(ctx, "rg1", "svc-pec", "pec-1", driver.PrivateEndpointConnectionConfig{
		Description: "approved for app",
	})
	if err != nil {
		t.Fatalf("UpsertPrivateEndpointConnection: %v", err)
	}

	if created.Status != "Approved" || created.Description != "approved for app" {
		t.Fatalf("created PEC mismatch: %+v", created)
	}

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := newSnapshotTestMock()
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got, err := dst.GetPrivateEndpointConnection(ctx, "rg1", "svc-pec", "pec-1")
	if err != nil || got.Description != "approved for app" {
		t.Fatalf("restored GetPrivateEndpointConnection mismatch: got %+v err=%v", got, err)
	}

	list, err := dst.ListPrivateEndpointConnections(ctx, "rg1", "svc-pec")
	if err != nil || len(list) != 1 || list[0].Description != "approved for app" {
		t.Fatalf("restored ListPrivateEndpointConnections mismatch: got %+v err=%v", list, err)
	}
}

func TestDeleteSharedPrivateLinkIdempotentAndMissingService(t *testing.T) {
	ctx := context.Background()
	m := newSnapshotTestMock()

	if _, err := m.CreateService(ctx, driver.ServiceConfig{
		Name: "svc-spl", ResourceGroup: "rg1", Location: "eastus",
	}); err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	if _, err := m.PutSharedPrivateLink(ctx, "rg1", "svc-spl", "link-1", "blob", "/subscriptions/sub/resourceGroups/rg1/providers/Microsoft.Storage/storageAccounts/acct"); err != nil {
		t.Fatalf("PutSharedPrivateLink: %v", err)
	}

	if err := m.DeleteSharedPrivateLink(ctx, "rg1", "svc-spl", "link-1"); err != nil {
		t.Fatalf("first DeleteSharedPrivateLink: %v", err)
	}

	if err := m.DeleteSharedPrivateLink(ctx, "rg1", "svc-spl", "link-1"); err != nil {
		t.Fatalf("second DeleteSharedPrivateLink: %v", err)
	}

	if err := m.DeleteSharedPrivateLink(ctx, "rg1", "svc-spl", "never-existed"); err != nil {
		t.Fatalf("DeleteSharedPrivateLink for never-existed link: %v", err)
	}

	if err := m.DeleteSharedPrivateLink(ctx, "rg1", "missing-svc", "link-1"); !errors.IsNotFound(err) {
		t.Fatalf("DeleteSharedPrivateLink on missing service: got %v, want NotFound", err)
	}
}
