package ai

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/azureai/driver"
)

func TestAccountAndProjectConnectionsLifecycle(t *testing.T) {
	ctx := context.Background()
	src := newSnapshotTestMock()

	if _, err := src.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-1", ResourceGroup: "rg-1", Location: "eastus", Kind: "AIServices",
	}); err != nil {
		t.Fatalf("create account: %v", err)
	}

	if _, err := src.CreateProject(ctx, driver.ProjectConfig{
		Account: "acct-1", ResourceGroup: "rg-1", Name: "proj-1", Location: "eastus",
	}); err != nil {
		t.Fatalf("create project: %v", err)
	}

	shared := true

	acctConn, err := src.CreateAccountConnection(ctx, driver.AccountConnectionConfig{
		ResourceGroup: "rg-1", Account: "acct-1", Name: "shared-aoai",
		AuthType: "ApiKey", Category: "AzureOpenAI", Target: "https://aoai.example.com",
		IsSharedToAll: &shared,
		Metadata:      map[string]string{"env": "prod"},
		Credentials:   map[string]any{"key": "secret-1"},
	})
	if err != nil {
		t.Fatalf("create account connection: %v", err)
	}

	if acctConn.AuthType != "ApiKey" || acctConn.Metadata["env"] != "prod" {
		t.Fatalf("unexpected account connection: %+v", acctConn)
	}

	if acctConn.Credentials["key"] != "secret-1" {
		t.Fatalf("provider should retain credentials.key, got %+v", acctConn.Credentials)
	}

	newTarget := "https://aoai-v2.example.com"

	patched, err := src.UpdateAccountConnection(ctx, "rg-1", "acct-1", "shared-aoai", driver.AccountConnectionUpdate{
		Target: &newTarget,
	})
	if err != nil || patched.Target != newTarget || patched.Category != "AzureOpenAI" {
		t.Fatalf("update account connection: %+v err=%v", patched, err)
	}

	if _, err := src.CreateProjectConnection(ctx, driver.AccountConnectionConfig{
		ResourceGroup: "rg-1", Account: "acct-1", Project: "proj-1", Name: "proj-aad",
		AuthType: "AAD", Category: "CognitiveSearch", Target: "https://search.example.com",
	}); err != nil {
		t.Fatalf("create project connection: %v", err)
	}

	// IncludeAll pulls shared account connection into project list.
	allConns, err := src.ListProjectConnections(ctx, "rg-1", "acct-1", "proj-1", driver.ConnectionListFilter{IncludeAll: true})
	if err != nil || len(allConns) != 2 {
		t.Fatalf("list project connections includeAll: %v len=%d", err, len(allConns))
	}

	filtered, err := src.ListProjectConnections(ctx, "rg-1", "acct-1", "proj-1",
		driver.ConnectionListFilter{Category: "CognitiveSearch"})
	if err != nil || len(filtered) != 1 || filtered[0].Name != "proj-aad" {
		t.Fatalf("filtered project connections: %+v err=%v", filtered, err)
	}

	// Snapshot/restore preserves both stores.
	raw, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := newSnapshotTestMock()
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("restore: %v", err)
	}

	if got, err := dst.GetProjectConnection(ctx, "rg-1", "acct-1", "proj-1", "proj-aad"); err != nil || got.AuthType != "AAD" {
		t.Fatalf("restored project connection: %+v err=%v", got, err)
	}

	if got, err := dst.GetAccountConnection(ctx, "rg-1", "acct-1", "shared-aoai"); err != nil || got.Credentials["key"] != "secret-1" {
		t.Fatalf("restored account connection should retain credentials.key, got %+v err=%v", got, err)
	}

	// Deleting project cascades its connections while preserving account connections.
	if err := dst.DeleteProject(ctx, "rg-1", "acct-1", "proj-1"); err != nil {
		t.Fatalf("delete project: %v", err)
	}

	if _, err := dst.GetProjectConnection(ctx, "rg-1", "acct-1", "proj-1", "proj-aad"); !errors.IsNotFound(err) {
		t.Fatalf("expected project connection cascaded, got %v", err)
	}

	if _, err := dst.GetAccountConnection(ctx, "rg-1", "acct-1", "shared-aoai"); err != nil {
		t.Fatalf("account connection should remain after project delete: %v", err)
	}
}
