package ai

import (
	"context"
	"reflect"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/azureai/driver"
	"github.com/stackshy/cloudemu/v2/services/azureidentity"
)

func assertResolvedIdentity(t *testing.T, label string, id *azureidentity.Identity) {
	t.Helper()

	if id == nil || id.PrincipalID == "" || id.TenantID == "" {
		t.Fatalf("%s identity = %+v, want resolved principalId and tenantId", label, id)
	}
}

func TestManagedIdentityAcrossAIResources(t *testing.T) {
	ctx := context.Background()
	src := newSnapshotTestMock()

	sys := &azureidentity.Identity{Type: "SystemAssigned"}

	if _, err := src.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-1", ResourceGroup: "rg-1", Location: "eastus",
	}); err != nil {
		t.Fatalf("create account: %v", err)
	}

	proj, err := src.CreateProject(ctx, driver.ProjectConfig{
		Account: "acct-1", ResourceGroup: "rg-1", Name: "proj-1", Location: "eastus", Identity: sys,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	assertResolvedIdentity(t, "project", proj.Identity)

	// PUT without identity or location preserves stored identity and location.
	projUpdated, err := src.CreateProject(ctx, driver.ProjectConfig{
		Account: "acct-1", ResourceGroup: "rg-1", Name: "proj-1", DisplayName: "renamed",
	})
	if err != nil || !reflect.DeepEqual(projUpdated.Identity, proj.Identity) || projUpdated.Location != "eastus" {
		t.Fatalf("project PUT lost identity or location: %+v err=%v", projUpdated, err)
	}

	ws, err := src.CreateMLWorkspace(ctx, driver.MLWorkspaceConfig{
		Name: "ws-1", ResourceGroup: "rg-1", Location: "eastus", Identity: sys,
	})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	assertResolvedIdentity(t, "workspace", ws.Identity)

	wsUpdated, err := src.CreateMLWorkspace(ctx, driver.MLWorkspaceConfig{
		Name: "ws-1", ResourceGroup: "rg-1", Location: "eastus", Description: "updated",
	})
	if err != nil || !reflect.DeepEqual(wsUpdated.Identity, ws.Identity) {
		t.Fatalf("workspace PUT lost identity: %+v err=%v", wsUpdated, err)
	}

	reg, err := src.CreateRegistry(ctx, driver.RegistryConfig{
		Name: "reg-1", ResourceGroup: "rg-1", Location: "eastus", Identity: sys,
	})
	if err != nil {
		t.Fatalf("create registry: %v", err)
	}

	assertResolvedIdentity(t, "registry", reg.Identity)

	regUpdated, err := src.CreateRegistry(ctx, driver.RegistryConfig{
		Name: "reg-1", ResourceGroup: "rg-1", Location: "eastus", Description: "updated",
	})
	if err != nil || !reflect.DeepEqual(regUpdated.Identity, reg.Identity) {
		t.Fatalf("registry PUT lost identity: %+v err=%v", regUpdated, err)
	}

	ep, err := src.CreateEndpoint(ctx, driver.EndpointConfig{
		Workspace: "ws-1", ResourceGroup: "rg-1", Name: "ep-1", Kind: "online", Identity: sys,
	})
	if err != nil {
		t.Fatalf("create endpoint: %v", err)
	}

	assertResolvedIdentity(t, "endpoint", ep.Identity)

	epUpdated, err := src.CreateEndpoint(ctx, driver.EndpointConfig{
		Workspace: "ws-1", ResourceGroup: "rg-1", Name: "ep-1", Kind: "online", Description: "updated",
	})
	if err != nil || !reflect.DeepEqual(epUpdated.Identity, ep.Identity) {
		t.Fatalf("endpoint PUT lost identity: %+v err=%v", epUpdated, err)
	}

	// Snapshot/restore keeps all four identities intact.
	raw, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := newSnapshotTestMock()
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("restore: %v", err)
	}

	if got, _ := dst.GetProject(ctx, "rg-1", "acct-1", "proj-1"); !reflect.DeepEqual(got.Identity, proj.Identity) {
		t.Fatalf("restored project identity mismatch: %+v", got.Identity)
	}

	if got, _ := dst.GetMLWorkspace(ctx, "rg-1", "ws-1"); !reflect.DeepEqual(got.Identity, ws.Identity) {
		t.Fatalf("restored workspace identity mismatch: %+v", got.Identity)
	}

	if got, _ := dst.GetRegistry(ctx, "rg-1", "reg-1"); !reflect.DeepEqual(got.Identity, reg.Identity) {
		t.Fatalf("restored registry identity mismatch: %+v", got.Identity)
	}

	if got, _ := dst.GetEndpoint(ctx, "rg-1", "ws-1", "online", "ep-1"); !reflect.DeepEqual(got.Identity, ep.Identity) {
		t.Fatalf("restored endpoint identity mismatch: %+v", got.Identity)
	}

	// PATCH identity=None removes workspace identity.
	cleared, err := dst.UpdateMLWorkspace(ctx, "rg-1", "ws-1", driver.MLWorkspaceUpdate{
		Identity: &azureidentity.Identity{Type: "None"},
	})
	if err != nil || cleared.Identity != nil {
		t.Fatalf("expected nil workspace identity after None, got %+v err=%v", cleared, err)
	}

	// Unsupported identity type is rejected without mutating existing resources.
	if _, err := dst.UpdateMLWorkspace(ctx, "rg-1", "ws-1", driver.MLWorkspaceUpdate{
		Identity: &azureidentity.Identity{Type: "Invalid"},
	}); !errors.IsInvalidArgument(err) {
		t.Fatalf("expected InvalidArgument for unsupported identity type, got %v", err)
	}

	if got, _ := dst.GetMLWorkspace(ctx, "rg-1", "ws-1"); got.Identity != nil {
		t.Fatalf("invalid identity PATCH mutated workspace: %+v", got.Identity)
	}

	// Repeating the same endpoint identity succeeds, but changing it is rejected.
	if _, err := dst.CreateEndpoint(ctx, driver.EndpointConfig{
		Workspace: "ws-1", ResourceGroup: "rg-1", Name: "ep-1", Kind: "online", Identity: sys,
	}); err != nil {
		t.Fatalf("repeating same endpoint identity failed: %v", err)
	}

	if _, err := dst.CreateEndpoint(ctx, driver.EndpointConfig{
		Workspace: "ws-1", ResourceGroup: "rg-1", Name: "ep-1", Kind: "online",
		Identity: &azureidentity.Identity{Type: "None"},
	}); !errors.IsInvalidArgument(err) {
		t.Fatalf("expected InvalidArgument changing endpoint identity, got %v", err)
	}

	if got, _ := dst.GetEndpoint(ctx, "rg-1", "ws-1", "online", "ep-1"); !reflect.DeepEqual(got.Identity, ep.Identity) {
		t.Fatalf("rejected endpoint PUT mutated identity: %+v", got.Identity)
	}
}
