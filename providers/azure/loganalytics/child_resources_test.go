package loganalytics

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const kindSearches = "savedSearches"

func putWorkspace(t *testing.T, m *Mock, cfg *driver.WorkspaceConfig) (*driver.Workspace, bool) {
	t.Helper()

	ws, created, err := m.CreateOrUpdateWorkspace(context.Background(), cfg)
	if err != nil {
		t.Fatalf("CreateOrUpdateWorkspace: %v", err)
	}

	return ws, created
}

func workspaceConfig(resourceGroup, name string) *driver.WorkspaceConfig {
	return &driver.WorkspaceConfig{LogGroupConfig: driver.LogGroupConfig{
		Name: name, Scope: scope.Scope{Subscription: "s", ResourceGroup: resourceGroup},
	}}
}

func TestCreateOrUpdateWorkspace(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())

	cfg := workspaceConfig("rg", "ws")
	cfg.Location, cfg.SKU, cfg.RetentionDays = "westus2", "Free", 7
	cfg.Settings.Features = map[string]any{"disableLocalAuth": true}

	first, created := putWorkspace(t, m, cfg)
	if !created || first.Meta.SKU != "Free" || first.Meta.Location != "westus2" || first.Meta.CustomerID == "" {
		t.Fatalf("create = %+v created %v", first, created)
	}

	// The SKU the update leaves out is the stored one, so its retention rule applies.
	bad := workspaceConfig("rg", "ws")
	bad.RetentionDays = 30

	if _, _, err := m.CreateOrUpdateWorkspace(ctx, bad); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("30 days on the Free tier = %v, want InvalidArgument", err)
	}

	second, created := putWorkspace(t, m, workspaceConfig("rg", "ws"))
	if created || second.Meta.CustomerID != first.Meta.CustomerID || second.Meta.SKU != "Free" || second.RetentionDays != 7 {
		t.Fatalf("update = %+v created %v, want the ids, SKU and retention kept", second, created)
	}

	if second.Meta.Settings.Features != nil {
		t.Fatalf("features after a PUT without them = %v, want the defaults", second.Meta.Settings.Features)
	}
}

func TestWorkspaceIsACopy(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())

	cfg := workspaceConfig("rg", "ws")
	cfg.Settings.Features = map[string]any{"k": "v"}
	ws, _ := putWorkspace(t, m, cfg)

	cfg.Settings.Features["k"] = "request"
	ws.Meta.Settings.Features["k"] = "answer"

	got, err := m.GetWorkspace(ctx, "s", "rg", "ws")
	if err != nil {
		t.Fatal(err)
	}

	if got.Meta.Settings.Features["k"] != "v" {
		t.Fatalf("feature = %v, want the stored v", got.Meta.Settings.Features["k"])
	}
}

func TestWorkspaceChildren(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())

	child := &driver.ChildResource{Kind: kindSearches, Name: "q2", Properties: map[string]any{"category": "c", "displayName": "d", "query": "x"}}
	if _, err := m.PutWorkspaceChild(ctx, "s", "rg", "ws", child); !cerrors.IsNotFound(err) {
		t.Fatalf("child of a missing workspace = %v, want NotFound", err)
	}

	putWorkspace(t, m, workspaceConfig("rg", "ws"))

	for _, name := range []string{"q2", "q1"} {
		child.Name = name
		if _, err := m.PutWorkspaceChild(ctx, "S", "RG", "ws", child); err != nil {
			t.Fatal(err)
		}
	}

	child.Properties["query"] = "changed"

	got, err := m.GetWorkspaceChild(ctx, "s", "rg", "ws", kindSearches, "q1")
	if err != nil || got.Properties["query"] != "x" {
		t.Fatalf("child = %+v %v, want the stored query", got, err)
	}

	list, err := m.ListWorkspaceChildren(ctx, "s", "rg", "ws", kindSearches)
	if err != nil || len(list) != 2 || list[0].Name != "q1" {
		t.Fatalf("children = %+v %v, want q1 and q2", list, err)
	}

	if existed, err := m.DeleteWorkspaceChild(ctx, "s", "rg", "ws", kindSearches, "q1"); err != nil || !existed {
		t.Fatalf("delete = %v %v, want the child deleted", existed, err)
	}

	_, err = m.DeleteWorkspaceChild(ctx, "s", "rg", "ws", kindSearches, "q1")
	if !cerrors.IsNotFound(err) || cerrors.Message(err) != "savedSearches q1 not found" {
		t.Fatalf("second delete = %v, want NotFound", err)
	}

	if existed, err := m.DeleteWorkspaceChild(ctx, "s", "rg", "ws", kindTables, "none"); err != nil || existed {
		t.Fatalf("delete of a missing table = %v %v, want no error", existed, err)
	}

	if _, err := m.GetWorkspaceChild(ctx, "s", "rg", "ws", kindSearches, "q1"); !cerrors.IsNotFound(err) {
		t.Fatalf("deleted child = %v, want NotFound", err)
	}
}

func TestPurgeResourceGroupDropsWorkspaces(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())

	putWorkspace(t, m, workspaceConfig("rg", "ws"))
	putWorkspace(t, m, workspaceConfig("other", "ws"))

	if _, err := m.CreateLogGroup(ctx, driver.LogGroupConfig{Name: "FunctionAppLogs"}); err != nil {
		t.Fatal(err)
	}

	if _, err := m.PutWorkspaceChild(ctx, "s", "rg", "ws", &driver.ChildResource{Kind: kindSearches, Name: "q", Properties: map[string]any{"category": "c", "displayName": "d", "query": "x"}}); err != nil {
		t.Fatal(err)
	}

	if err := m.Purge(ctx, scope.Scope{Subscription: "S", ResourceGroup: "RG"}); err != nil {
		t.Fatal(err)
	}

	all, err := m.ListWorkspaces(ctx, scope.Scope{})
	if err != nil || len(all) != 2 {
		t.Fatalf("workspaces left = %+v %v, want the other group's and the unscoped one", all, err)
	}

	// A workspace created again under the name starts without the old children.
	putWorkspace(t, m, workspaceConfig("rg", "ws"))

	if list, err := m.ListWorkspaceChildren(ctx, "s", "rg", "ws", kindSearches); err != nil || len(list) != 0 {
		t.Fatalf("children after purge = %+v %v, want none", list, err)
	}

	if err := m.DeleteWorkspace(ctx, "s", "rg", "missing"); !cerrors.IsNotFound(err) {
		t.Fatalf("delete of a missing workspace = %v, want NotFound", err)
	}
}

// Table, saved search and data export values Azure refuses.
func TestChildValueChecks(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())
	putWorkspace(t, m, workspaceConfig("rg", "ws"))

	for _, child := range []*driver.ChildResource{
		{Kind: "tables", Name: "MyTable", Properties: map[string]any{"retentionInDays": 9999.0}},
		{Kind: "tables", Name: "MyTable", Properties: map[string]any{"plan": "Banana"}},
		{Kind: kindSearches, Name: "s1"},
		{Kind: "dataExportRules", Name: "r1"},
	} {
		if _, err := m.PutWorkspaceChild(ctx, "s", "rg", "ws", child); err == nil {
			t.Errorf("child %+v accepted", child)
		}
	}
}
