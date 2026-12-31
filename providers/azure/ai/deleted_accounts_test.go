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
	"github.com/stackshy/cloudemu/v2/services/azureidentity"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestDeletedAccountLifecycleRestorePurgeAndExpiry(t *testing.T) {
	ctx := context.Background()
	fc := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("eastus"), config.WithAccountID("sub-1"))
	m := New(opts)

	created, err := m.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-sd", ResourceGroup: "rg-1", Location: "East US", Kind: "OpenAI",
		Tags:     map[string]string{"env": "prod"},
		Identity: &azureidentity.Identity{Type: "SystemAssigned"},
	})
	if err != nil {
		t.Fatalf("create account: %v", err)
	}

	if err := m.DeleteAccount(ctx, "rg-1", "acct-sd"); err != nil {
		t.Fatalf("delete account: %v", err)
	}

	// Deleted account is visible via Get (with normalized location) and List.
	del, err := m.GetDeletedAccount(ctx, "eastus", "rg-1", "acct-sd")
	if err != nil {
		t.Fatalf("get deleted account: %v", err)
	}

	if del.Account.ID != created.ID || del.DeletionDate == "" || del.ScheduledPurgeDate == "" {
		t.Fatalf("unexpected deleted account: %+v", del)
	}

	list, err := m.ListDeletedAccounts(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list deleted accounts: %v len=%d", err, len(list))
	}

	// Non-restore create with the same name is rejected while soft-deleted.
	if _, err := m.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-sd", ResourceGroup: "rg-1", Location: "eastus",
	}); !errors.IsAlreadyExists(err) {
		t.Fatalf("expected AlreadyExists for soft-deleted name, got %v", err)
	}

	// Snapshot/restore preserves soft-deleted accounts.
	raw, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := New(opts)
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("restore snapshot: %v", err)
	}

	if _, err := dst.GetDeletedAccount(ctx, "eastus", "rg-1", "acct-sd"); err != nil {
		t.Fatalf("deleted account lost after snapshot restore: %v", err)
	}

	// Restore brings back original ID, tags, and identity.
	restored, err := dst.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-sd", ResourceGroup: "rg-1", Location: "eastus", Restore: true,
	})
	if err != nil {
		t.Fatalf("restore account: %v", err)
	}

	if restored.ID != created.ID || restored.Tags["env"] != "prod" ||
		restored.Identity == nil || restored.Identity.PrincipalID != created.Identity.PrincipalID {
		t.Fatalf("restored account mismatch: got %+v want %+v", restored, created)
	}

	// Repeating restore on an already-live account succeeds idempotently.
	restoredAgain, err := dst.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-sd", ResourceGroup: "rg-1", Location: "East US", Restore: true,
	})
	if err != nil || restoredAgain.ID != created.ID {
		t.Fatalf("idempotent repeat restore failed: got %+v err=%v", restoredAgain, err)
	}

	// Delete again and purge permanently.
	if err := dst.DeleteAccount(ctx, "rg-1", "acct-sd"); err != nil {
		t.Fatalf("second delete: %v", err)
	}

	if err := dst.PurgeDeletedAccount(ctx, "eastus", "rg-1", "acct-sd"); err != nil {
		t.Fatalf("purge account: %v", err)
	}

	if _, err := dst.GetDeletedAccount(ctx, "eastus", "rg-1", "acct-sd"); !errors.IsNotFound(err) {
		t.Fatalf("expected NotFound after purge, got %v", err)
	}

	// Name is free again after purge.
	recreated, err := dst.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-sd", ResourceGroup: "rg-1", Location: "eastus",
	})
	if err != nil {
		t.Fatalf("recreate after purge: %v", err)
	}

	// Attach child resources before expiry to verify automatic cleanup.
	if _, err := dst.CreateRaiPolicy(ctx, driver.RaiPolicyConfig{
		Account: recreated.Name, ResourceGroup: "rg-1", Name: "pol-expire", BasePolicy: "Microsoft.Default",
	}); err != nil {
		t.Fatalf("create child rai policy: %v", err)
	}

	if _, err := dst.CreateRaiBlocklist(ctx, driver.RaiBlocklistConfig{
		Account: recreated.Name, ResourceGroup: "rg-1", Name: "bl-expire",
	}); err != nil {
		t.Fatalf("create child rai blocklist: %v", err)
	}

	// Soft-deleted accounts expire after 48 hours and purge orphaned children.
	if err := dst.DeleteAccount(ctx, "rg-1", recreated.Name); err != nil {
		t.Fatalf("third delete: %v", err)
	}

	fc.Advance(49 * time.Hour)

	if _, err := dst.GetDeletedAccount(ctx, "eastus", "rg-1", "acct-sd"); !errors.IsNotFound(err) {
		t.Fatalf("expected NotFound after retention expiry, got %v", err)
	}

	if _, err := dst.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-sd", ResourceGroup: "rg-1", Location: "eastus",
	}); err != nil {
		t.Fatalf("recreate after expiry: %v", err)
	}

	if _, err := dst.GetRaiPolicy(ctx, "rg-1", "acct-sd", "pol-expire"); !errors.IsNotFound(err) {
		t.Fatalf("expected expired account child policy to be purged, got %v", err)
	}

	if _, err := dst.GetRaiBlocklist(ctx, "rg-1", "acct-sd", "bl-expire"); !errors.IsNotFound(err) {
		t.Fatalf("expected expired account child blocklist to be purged, got %v", err)
	}

	// Purge with different resource group casing cleans up children stored under original casing.
	if _, err := dst.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-case", ResourceGroup: "RG-Case", Location: "eastus",
	}); err != nil {
		t.Fatalf("create mixed-case account: %v", err)
	}

	if _, err := dst.CreateRaiPolicy(ctx, driver.RaiPolicyConfig{
		Account: "acct-case", ResourceGroup: "RG-Case", Name: "pol-case", BasePolicy: "Microsoft.Default",
	}); err != nil {
		t.Fatalf("create mixed-case policy: %v", err)
	}

	if _, err := dst.CreateRaiBlocklist(ctx, driver.RaiBlocklistConfig{
		Account: "acct-case", ResourceGroup: "RG-Case", Name: "bl-case",
	}); err != nil {
		t.Fatalf("create mixed-case blocklist: %v", err)
	}

	if err := dst.DeleteAccount(ctx, "RG-Case", "acct-case"); err != nil {
		t.Fatalf("delete mixed-case account: %v", err)
	}

	if err := dst.PurgeDeletedAccount(ctx, "eastus", "rg-case", "acct-case"); err != nil {
		t.Fatalf("purge mixed-case account with lowercase rg: %v", err)
	}

	if _, err := dst.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-case", ResourceGroup: "RG-Case", Location: "eastus",
	}); err != nil {
		t.Fatalf("recreate mixed-case account: %v", err)
	}

	if _, err := dst.GetRaiPolicy(ctx, "RG-Case", "acct-case", "pol-case"); !errors.IsNotFound(err) {
		t.Fatalf("expected mixed-case policy to be purged, got %v", err)
	}

	if _, err := dst.GetRaiBlocklist(ctx, "RG-Case", "acct-case", "bl-case"); !errors.IsNotFound(err) {
		t.Fatalf("expected mixed-case blocklist to be purged, got %v", err)
	}
}

func TestDeletedAccountSurvivesGroupPurgeAndCleansDataPlane(t *testing.T) {
	ctx := context.Background()
	fc := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("eastus"), config.WithAccountID("sub-1"))
	m := New(opts)

	// Create two accounts in rg-1: one soft-deleted (must survive RG purge), one live (must be purged).
	if _, err := m.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-keep", ResourceGroup: "rg-1", Location: "eastus",
	}); err != nil {
		t.Fatalf("create acct-keep: %v", err)
	}

	if _, err := m.CreateRaiPolicy(ctx, driver.RaiPolicyConfig{
		Account: "acct-keep", ResourceGroup: "rg-1", Name: "pol-keep", BasePolicy: "Microsoft.Default",
	}); err != nil {
		t.Fatalf("create pol-keep: %v", err)
	}

	asst, err := m.CreateAssistant(ctx, driver.AssistantConfig{Account: "acct-keep", Model: "gpt-4o", Name: "helper"})
	if err != nil {
		t.Fatalf("create assistant: %v", err)
	}

	thread, err := m.CreateThread(ctx, "acct-keep")
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}

	if _, err := m.CreateMessage(ctx, "acct-keep", thread.ID, "user", "hi"); err != nil {
		t.Fatalf("create message: %v", err)
	}

	run, err := m.CreateRun(ctx, "acct-keep", thread.ID, asst.ID)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}

	if _, err := m.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-live", ResourceGroup: "rg-1", Location: "eastus",
	}); err != nil {
		t.Fatalf("create acct-live: %v", err)
	}

	if _, err := m.CreateRaiPolicy(ctx, driver.RaiPolicyConfig{
		Account: "acct-live", ResourceGroup: "rg-1", Name: "pol-live", BasePolicy: "Microsoft.Default",
	}); err != nil {
		t.Fatalf("create pol-live: %v", err)
	}

	if err := m.DeleteAccount(ctx, "rg-1", "acct-keep"); err != nil {
		t.Fatalf("soft-delete acct-keep: %v", err)
	}

	// Simulate deleting rg-1.
	if err := m.Purge(ctx, scope.Scope{ResourceGroup: "rg-1"}); err != nil {
		t.Fatalf("purge rg-1: %v", err)
	}

	if _, err := m.GetAccount(ctx, "rg-1", "acct-live"); !errors.IsNotFound(err) {
		t.Fatalf("expected live account to be purged with group, got %v", err)
	}

	if _, err := m.GetRaiPolicy(ctx, "rg-1", "acct-live", "pol-live"); !errors.IsNotFound(err) {
		t.Fatalf("expected live account policy to be purged with group, got %v", err)
	}

	if _, err := m.GetDeletedAccount(ctx, "eastus", "rg-1", "acct-keep"); err != nil {
		t.Fatalf("soft-deleted account must survive group purge: %v", err)
	}

	// Simulate recreating rg-1 and restoring acct-keep; its child and data-plane records are intact.
	if _, err := m.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-keep", ResourceGroup: "rg-1", Location: "eastus", Restore: true,
	}); err != nil {
		t.Fatalf("restore acct-keep after group purge: %v", err)
	}

	// Repeated restore with different resource-group casing succeeds.
	if _, err := m.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-keep", ResourceGroup: "RG-1", Location: "East US", Restore: true,
	}); err != nil {
		t.Fatalf("repeated restore with different rg casing failed: %v", err)
	}

	if _, err := m.GetRaiPolicy(ctx, "rg-1", "acct-keep", "pol-keep"); err != nil {
		t.Fatalf("expected restored account policy to remain intact: %v", err)
	}

	if _, err := m.GetAssistant(ctx, "acct-keep", asst.ID); err != nil {
		t.Fatalf("expected restored account assistant to remain intact: %v", err)
	}

	// Purging the soft-deleted account removes assistants, threads, messages, and runs.
	if err := m.DeleteAccount(ctx, "rg-1", "acct-keep"); err != nil {
		t.Fatalf("soft-delete acct-keep for purge: %v", err)
	}

	if err := m.PurgeDeletedAccount(ctx, "eastus", "rg-1", "acct-keep"); err != nil {
		t.Fatalf("purge acct-keep: %v", err)
	}

	if _, err := m.GetAssistant(ctx, "acct-keep", asst.ID); !errors.IsNotFound(err) {
		t.Fatalf("expected assistant to be purged, got %v", err)
	}

	if _, err := m.GetThread(ctx, "acct-keep", thread.ID); !errors.IsNotFound(err) {
		t.Fatalf("expected thread to be purged, got %v", err)
	}

	if _, err := m.GetRun(ctx, "acct-keep", thread.ID, run.ID); !errors.IsNotFound(err) {
		t.Fatalf("expected run to be purged, got %v", err)
	}

	if len(m.messages.Keys()) != 0 {
		t.Fatalf("expected messages store empty after purge, got %v", m.messages.Keys())
	}
}
