package ai

import (
	"context"
	"reflect"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/azureai/driver"
)

func TestRaiPolicyOmittedModeAndTags(t *testing.T) {
	ctx := context.Background()
	src := newSnapshotTestMock()

	if _, err := src.CreateAccount(ctx, driver.AccountConfig{
		Name: "acct-1", ResourceGroup: "rg-1", Location: "eastus", Kind: "OpenAI",
	}); err != nil {
		t.Fatalf("create account: %v", err)
	}

	tags := map[string]string{"env": "prod", "owner": "ml"}

	created, err := src.CreateRaiPolicy(ctx, driver.RaiPolicyConfig{
		Account: "acct-1", ResourceGroup: "rg-1", Name: "pol-empty-mode",
		BasePolicy: "Microsoft.Default", Tags: tags,
	})
	if err != nil {
		t.Fatalf("create rai policy: %v", err)
	}

	if created.Mode != "" {
		t.Fatalf("Mode = %q, want empty when omitted", created.Mode)
	}

	// Mutating the caller's map must not mutate stored state.
	tags["env"] = "mutated"

	got, err := src.GetRaiPolicy(ctx, "rg-1", "acct-1", "pol-empty-mode")
	if err != nil {
		t.Fatalf("get rai policy: %v", err)
	}

	if got.Mode != "" {
		t.Fatalf("stored Mode = %q, want empty", got.Mode)
	}

	wantTags := map[string]string{"env": "prod", "owner": "ml"}
	if !reflect.DeepEqual(got.Tags, wantTags) {
		t.Fatalf("Tags = %v, want %v", got.Tags, wantTags)
	}

	got.Tags["extra"] = "bad"

	list, err := src.ListRaiPolicies(ctx, "rg-1", "acct-1")
	if err != nil || len(list) != 1 {
		t.Fatalf("list rai policies: %v len=%d", err, len(list))
	}

	if !reflect.DeepEqual(list[0].Tags, wantTags) {
		t.Fatalf("listed Tags = %v, want %v", list[0].Tags, wantTags)
	}

	// Explicit mode is preserved.
	explicit, err := src.CreateRaiPolicy(ctx, driver.RaiPolicyConfig{
		Account: "acct-1", ResourceGroup: "rg-1", Name: "pol-blocking",
		Mode: "Blocking", BasePolicy: "Microsoft.Default",
	})
	if err != nil {
		t.Fatalf("create blocking policy: %v", err)
	}

	if explicit.Mode != "Blocking" {
		t.Fatalf("explicit Mode = %q, want Blocking", explicit.Mode)
	}

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := newSnapshotTestMock()
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("restore: %v", err)
	}

	restored, err := dst.GetRaiPolicy(ctx, "rg-1", "acct-1", "pol-empty-mode")
	if err != nil {
		t.Fatalf("get restored policy: %v", err)
	}

	if restored.Mode != "" || !reflect.DeepEqual(restored.Tags, wantTags) {
		t.Fatalf("restored policy = %+v, want empty mode and tags %v", restored, wantTags)
	}
}
