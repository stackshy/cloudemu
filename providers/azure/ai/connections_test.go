package ai

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/azureai/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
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

func seedAccountAndConnections(t *testing.T, ctx context.Context, m *Mock, rg, acct, proj string) {
	t.Helper()

	if _, err := m.CreateAccount(ctx, driver.AccountConfig{
		Name: acct, ResourceGroup: rg, Location: "eastus", Kind: "AIServices",
	}); err != nil {
		t.Fatalf("create account %s: %v", acct, err)
	}

	if _, err := m.CreateProject(ctx, driver.ProjectConfig{
		Account: acct, ResourceGroup: rg, Name: proj, Location: "eastus",
	}); err != nil {
		t.Fatalf("create project %s: %v", proj, err)
	}

	if _, err := m.CreateAccountConnection(ctx, driver.AccountConnectionConfig{
		ResourceGroup: rg, Account: acct, Name: "ac-1",
		AuthType: "ApiKey", Category: "AzureOpenAI", Target: "https://aoai.example.com",
		Credentials: map[string]any{"key": "secret"},
	}); err != nil {
		t.Fatalf("create account connection for %s: %v", acct, err)
	}

	if _, err := m.CreateProjectConnection(ctx, driver.AccountConnectionConfig{
		ResourceGroup: rg, Account: acct, Project: proj, Name: "pc-1",
		AuthType: "AAD", Category: "CognitiveSearch", Target: "https://search.example.com",
	}); err != nil {
		t.Fatalf("create project connection for %s: %v", acct, err)
	}
}

func assertConnectionsNotFound(t *testing.T, ctx context.Context, m *Mock, rg, acct, proj string) {
	t.Helper()

	if _, err := m.GetAccountConnection(ctx, rg, acct, "ac-1"); !errors.IsNotFound(err) {
		t.Fatalf("GetAccountConnection(%s): got %v, want NotFound", acct, err)
	}

	if _, err := m.ListAccountConnections(ctx, rg, acct, driver.ConnectionListFilter{}); !errors.IsNotFound(err) {
		t.Fatalf("ListAccountConnections(%s): got %v, want NotFound", acct, err)
	}

	if _, err := m.GetProjectConnection(ctx, rg, acct, proj, "pc-1"); !errors.IsNotFound(err) {
		t.Fatalf("GetProjectConnection(%s): got %v, want NotFound", acct, err)
	}

	if _, err := m.ListProjectConnections(ctx, rg, acct, proj, driver.ConnectionListFilter{}); !errors.IsNotFound(err) {
		t.Fatalf("ListProjectConnections(%s): got %v, want NotFound", acct, err)
	}
}

func TestAccountConnectionsSoftDeletePurgeRestoreAndExpiry(t *testing.T) {
	ctx := context.Background()
	fc := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(fc), config.WithRegion("eastus"), config.WithAccountID("sub-1")))

	seedAccountAndConnections(t, ctx, m, "rg-1", "acct-sd", "proj-1")
	seedAccountAndConnections(t, ctx, m, "rg-1", "acct-live", "proj-1")

	// Soft-deleting hides connections immediately.
	if err := m.DeleteAccount(ctx, "rg-1", "acct-sd"); err != nil {
		t.Fatalf("soft-delete acct-sd: %v", err)
	}

	assertConnectionsNotFound(t, ctx, m, "rg-1", "acct-sd", "proj-1")

	// RG Purge deletes live account's connections while preserving soft-deleted account's connections.
	if err := m.Purge(ctx, scope.Scope{ResourceGroup: "rg-1"}); err != nil {
		t.Fatalf("purge rg-1: %v", err)
	}

	if _, err := m.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-live", ResourceGroup: "rg-1", Location: "eastus", Kind: "AIServices",
	}); err != nil {
		t.Fatalf("recreate acct-live: %v", err)
	}

	if conns, err := m.ListAccountConnections(ctx, "rg-1", "acct-live", driver.ConnectionListFilter{}); err != nil || len(conns) != 0 {
		t.Fatalf("live account connections should be purged with RG, got %+v err=%v", conns, err)
	}

	if _, err := m.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-sd", ResourceGroup: "rg-1", Location: "eastus", Restore: true,
	}); err != nil {
		t.Fatalf("restore acct-sd: %v", err)
	}

	if _, err := m.GetAccountConnection(ctx, "rg-1", "acct-sd", "ac-1"); err != nil {
		t.Fatalf("restored account connection missing: %v", err)
	}

	if _, err := m.GetProjectConnection(ctx, "rg-1", "acct-sd", "proj-1", "pc-1"); err != nil {
		t.Fatalf("restored project connection missing: %v", err)
	}

	// Explicit purge removes connections so a recreated same-named account starts empty.
	if err := m.DeleteAccount(ctx, "rg-1", "acct-sd"); err != nil {
		t.Fatalf("second soft-delete acct-sd: %v", err)
	}

	if err := m.PurgeDeletedAccount(ctx, "eastus", "rg-1", "acct-sd"); err != nil {
		t.Fatalf("purge deleted acct-sd: %v", err)
	}

	assertAccountRecreatesEmptyConnections(t, ctx, m, "rg-1", "acct-sd", "proj-1")

	// Soft-delete TTL expiry also removes connections.
	seedAccountAndConnections(t, ctx, m, "rg-1", "acct-exp", "proj-1")

	if err := m.DeleteAccount(ctx, "rg-1", "acct-exp"); err != nil {
		t.Fatalf("soft-delete acct-exp: %v", err)
	}

	fc.Advance(accountSoftDeleteRetention + time.Minute)
	assertAccountRecreatesEmptyConnections(t, ctx, m, "rg-1", "acct-exp", "proj-1")
}

func assertAccountRecreatesEmptyConnections(t *testing.T, ctx context.Context, m *Mock, rg, acct, proj string) {
	t.Helper()

	if _, err := m.CreateAccount(ctx, driver.AccountConfig{
		Name: acct, ResourceGroup: rg, Location: "eastus", Kind: "AIServices",
	}); err != nil {
		t.Fatalf("recreate %s: %v", acct, err)
	}

	if conns, err := m.ListAccountConnections(ctx, rg, acct, driver.ConnectionListFilter{}); err != nil || len(conns) != 0 {
		t.Fatalf("expected 0 account connections after recreate of %s, got %+v err=%v", acct, conns, err)
	}

	if _, err := m.CreateProject(ctx, driver.ProjectConfig{
		Account: acct, ResourceGroup: rg, Name: proj, Location: "eastus",
	}); err != nil {
		t.Fatalf("recreate project %s/%s: %v", acct, proj, err)
	}

	if conns, err := m.ListProjectConnections(ctx, rg, acct, proj, driver.ConnectionListFilter{}); err != nil || len(conns) != 0 {
		t.Fatalf("expected 0 project connections after recreate of %s/%s, got %+v err=%v", acct, proj, conns, err)
	}
}
