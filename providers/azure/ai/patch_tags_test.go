package ai

import (
	"context"
	"reflect"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/azureai/driver"
)

func TestUpdateAccountReplacesTags(t *testing.T) {
	ctx := context.Background()
	m := newSnapshotTestMock()

	if _, err := m.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-1", ResourceGroup: "rg-1", Location: "eastus",
		Tags: map[string]string{"a": "1", "b": "2"},
	}); err != nil {
		t.Fatalf("create account: %v", err)
	}

	// Nil tags leaves existing tags intact.
	sku := "S1"

	got, err := m.UpdateAccount(ctx, "rg-1", "acct-1", driver.AccountUpdate{SKUName: &sku})
	if err != nil {
		t.Fatalf("update sku: %v", err)
	}

	if !reflect.DeepEqual(got.Tags, map[string]string{"a": "1", "b": "2"}) {
		t.Fatalf("Tags after nil patch = %v, want {a:1 b:2}", got.Tags)
	}

	// Non-nil tags replaces wholesale, dropping removed keys.
	replaced := map[string]string{"b": "3", "c": "4"}

	got, err = m.UpdateAccount(ctx, "rg-1", "acct-1", driver.AccountUpdate{Tags: &replaced})
	if err != nil {
		t.Fatalf("replace tags: %v", err)
	}

	if !reflect.DeepEqual(got.Tags, replaced) {
		t.Fatalf("Tags after replace = %v, want %v", got.Tags, replaced)
	}

	// Empty map clears all tags.
	empty := map[string]string{}

	got, err = m.UpdateAccount(ctx, "rg-1", "acct-1", driver.AccountUpdate{Tags: &empty})
	if err != nil {
		t.Fatalf("clear tags: %v", err)
	}

	if len(got.Tags) != 0 {
		t.Fatalf("Tags after empty replace = %v, want empty", got.Tags)
	}
}

func TestUpdateMLWorkspaceReplacesTags(t *testing.T) {
	ctx := context.Background()
	m := newSnapshotTestMock()

	if _, err := m.CreateMLWorkspace(ctx, driver.MLWorkspaceConfig{
		Name: "ws-1", ResourceGroup: "rg-1", Location: "eastus",
		Tags: map[string]string{"a": "1", "b": "2"},
	}); err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	// Nil tags leaves existing tags intact.
	desc := "updated"

	got, err := m.UpdateMLWorkspace(ctx, "rg-1", "ws-1", driver.MLWorkspaceUpdate{Description: &desc})
	if err != nil {
		t.Fatalf("update description: %v", err)
	}

	if !reflect.DeepEqual(got.Tags, map[string]string{"a": "1", "b": "2"}) {
		t.Fatalf("Tags after nil patch = %v, want {a:1 b:2}", got.Tags)
	}

	// Non-nil tags replaces wholesale, dropping removed keys.
	replaced := map[string]string{"b": "3", "c": "4"}

	got, err = m.UpdateMLWorkspace(ctx, "rg-1", "ws-1", driver.MLWorkspaceUpdate{Tags: &replaced})
	if err != nil {
		t.Fatalf("replace tags: %v", err)
	}

	if !reflect.DeepEqual(got.Tags, replaced) {
		t.Fatalf("Tags after replace = %v, want %v", got.Tags, replaced)
	}

	// Empty map clears all tags.
	empty := map[string]string{}

	got, err = m.UpdateMLWorkspace(ctx, "rg-1", "ws-1", driver.MLWorkspaceUpdate{Tags: &empty})
	if err != nil {
		t.Fatalf("clear tags: %v", err)
	}

	if len(got.Tags) != 0 {
		t.Fatalf("Tags after empty replace = %v, want empty", got.Tags)
	}
}
