package ai

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/azureai/driver"
)

func TestMLWorkspaceSKU(t *testing.T) {
	ctx := context.Background()
	m := newSnapshotTestMock()

	check := func(step string, ws *driver.MLWorkspace, err error, name, tier string) {
		t.Helper()

		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}

		if ws.SKUName != name || ws.SKUTier != tier {
			t.Errorf("%s: sku = %s/%s, want %s/%s", step, ws.SKUName, ws.SKUTier, name, tier)
		}
	}

	cfg := driver.MLWorkspaceConfig{Name: "ws1", ResourceGroup: "rg-1", Location: "eastus"}
	ws, err := m.CreateMLWorkspace(ctx, cfg)
	check("create without a sku", ws, err, "Basic", "Basic")

	name, tier := "Standard", "Premium"
	ws, err = m.UpdateMLWorkspace(ctx, "rg-1", "ws1", driver.MLWorkspaceUpdate{SKUName: &name, SKUTier: &tier})
	check("patch the sku", ws, err, "Standard", "Premium")

	ws, err = m.UpdateMLWorkspace(ctx, "rg-1", "ws1", driver.MLWorkspaceUpdate{Description: &name})
	check("patch something else", ws, err, "Standard", "Premium")

	cfg.SKUName = "Free"
	ws, err = m.CreateMLWorkspace(ctx, cfg)
	check("put with a name only", ws, err, "Free", "Free")

	all, err := m.ListMLWorkspaces(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("list = %v, %v", all, err)
	}

	check("list", &all[0], nil, "Free", "Free")
}
