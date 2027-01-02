package loganalytics

import (
	"context"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

func TestValidateWorkspaceRetention(t *testing.T) {
	cases := []struct {
		sku       string
		retention int
		ok        bool
	}{
		{"PerGB2018", 0, true},
		{"PerGB2018", 30, true},
		{"PerGB2018", 730, true},
		{"PerGB2018", 5, false},
		{"", 29, false},
		{"PerGB2018", 731, false},
		{"Free", 7, true},
		{"free", 30, false},
		{"CapacityReservation", 30, true},
		{"Banana", 30, false},
		{"Banana", 0, false},
	}

	for _, tc := range cases {
		err := ValidateWorkspace(tc.sku, tc.retention)
		if tc.ok && err != nil {
			t.Errorf("ValidateWorkspace(%q, %d) = %v, want nil", tc.sku, tc.retention, err)
		}

		if !tc.ok && !cerrors.IsInvalidArgument(err) {
			t.Errorf("ValidateWorkspace(%q, %d) = %v, want InvalidArgument", tc.sku, tc.retention, err)
		}
	}
}

func TestCreateOrUpdateWorkspaceValidation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	badQuota := -5.0
	uncapped := -1.0
	zeroQuota := 0.0

	base := func(name, location string) *driver.WorkspaceConfig {
		cfg := workspaceConfig("rg", name)
		cfg.Location = location

		return cfg
	}

	for _, name := range []string{"bad_name_!", "-lead", "trail-", "ab", "abc", "", strings.Repeat("a", 64)} {
		if _, _, err := m.CreateOrUpdateWorkspace(ctx, base(name, "eastus")); !cerrors.IsInvalidArgument(err) {
			t.Errorf("name %q = %v, want InvalidArgument", name, err)
		}
	}

	for _, name := range []string{"abcd", strings.Repeat("a", 63)} {
		if _, _, err := m.CreateOrUpdateWorkspace(ctx, base(name, "eastus")); err != nil {
			t.Errorf("valid boundary name len=%d = %v, want nil", len(name), err)
		}
	}

	if _, _, err := m.CreateOrUpdateWorkspace(ctx, base("ws-one", "")); !cerrors.IsInvalidArgument(err) {
		t.Errorf("missing location = %v, want InvalidArgument", err)
	}

	ws, created := putWorkspace(t, m, base("ws-one", "eastus"))
	if !created || ws.Meta.Location != "eastus" {
		t.Fatalf("create = %+v created %v", ws, created)
	}

	if _, _, err := m.CreateOrUpdateWorkspace(ctx, base("ws-one", "westus")); !cerrors.IsFailedPrecondition(err) {
		t.Errorf("location change = %v, want FailedPrecondition", err)
	}

	if _, _, err := m.CreateOrUpdateWorkspace(ctx, base("ws-one", "East US")); err != nil {
		t.Errorf("same normalized location = %v, want nil", err)
	}

	badCases := []struct {
		name string
		edit func(*driver.WorkspaceConfig)
	}{
		{"unknown SKU", func(c *driver.WorkspaceConfig) { c.SKU = "Banana" }},
		{"daily cap below -1", func(c *driver.WorkspaceConfig) { c.Settings.DailyQuotaGb = &badQuota }},
		{"bad query access", func(c *driver.WorkspaceConfig) { c.Settings.QueryAccess = "Maybe" }},
		{"bad ingestion access", func(c *driver.WorkspaceConfig) { c.Settings.IngestionAccess = "Maybe" }},
	}

	for _, tc := range badCases {
		cfg := base("ws-one", "eastus")
		tc.edit(cfg)

		if _, _, err := m.CreateOrUpdateWorkspace(ctx, cfg); !cerrors.IsInvalidArgument(err) {
			t.Errorf("%s = %v, want InvalidArgument", tc.name, err)
		}
	}

	for _, q := range []float64{uncapped, zeroQuota} {
		cfg := base("ws-one", "eastus")
		cfg.Settings.DailyQuotaGb = &q
		cfg.Settings.IngestionAccess = "Disabled"
		cfg.Settings.QueryAccess = "Enabled"

		if _, _, err := m.CreateOrUpdateWorkspace(ctx, cfg); err != nil {
			t.Errorf("valid update (quota=%v) = %v, want nil", q, err)
		}
	}

	meta := m.arm.UpsertMeta("s/rg/ws-one", ws.ResourceID, "westus", "", driver.WorkspaceSettings{})
	if meta.Location != "eastus" {
		t.Errorf("UpsertMeta overwrote location: got %q, want eastus", meta.Location)
	}
}

func TestARMStateSurvivesSnapshot(t *testing.T) {
	ctx := context.Background()
	src := New(config.NewOptions())
	quota := 2.5

	meta := src.arm.UpsertMeta("s/rg/ws", "/subscriptions/s/resourceGroups/rg/providers/Microsoft.OperationalInsights/workspaces/ws",
		"westus2", "", driver.WorkspaceSettings{DailyQuotaGb: &quota})
	src.arm.SetChild(&driver.ChildResource{Workspace: "s/rg/ws", Kind: "savedSearches", Name: "q1", Properties: map[string]any{"query": "x"}})

	snap, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := New(config.NewOptions())
	if err := dst.Restore(ctx, snap); err != nil {
		t.Fatal(err)
	}

	got := dst.arm.Meta("s/rg/ws", "ignored")
	if got.CustomerID != meta.CustomerID || got.SKU != defaultSKUName || got.Settings.DailyQuota() != quota || got.Location != "westus2" {
		t.Fatalf("meta after restore = %+v, want %+v", got, meta)
	}

	if c, ok := dst.arm.Child("s/rg/ws", "savedSearches", "q1"); !ok || c.Properties["query"] != "x" {
		t.Fatalf("child after restore = %+v %v", c, ok)
	}

	dst.arm.DeleteWorkspace("s/rg/ws")

	if got := dst.arm.Children("s/rg/ws", "savedSearches"); len(got) != 0 {
		t.Fatalf("children after workspace delete = %d", len(got))
	}
}

func TestARMStateChildrenAndSKU(t *testing.T) {
	s := NewARMState()

	if s.SKU("ws") != "" {
		t.Fatal("SKU of a missing workspace")
	}

	s.SetChild(&driver.ChildResource{Workspace: "ws", Kind: "savedSearches", Name: "q1"})
	s.SetChild(&driver.ChildResource{Workspace: "ws", Kind: "savedSearches", Name: "q2"})

	if !s.DeleteChild("ws", "savedSearches", "q1") || s.DeleteChild("ws", "savedSearches", "q1") {
		t.Fatal("DeleteChild")
	}

	if got := s.Children("ws", "savedSearches"); len(got) != 1 || got[0].Name != "q2" {
		t.Fatalf("children = %+v", got)
	}

	s.DeleteWorkspace("ws")

	if len(s.Children("ws", "savedSearches")) != 0 {
		t.Fatal("children survive workspace delete")
	}
}
