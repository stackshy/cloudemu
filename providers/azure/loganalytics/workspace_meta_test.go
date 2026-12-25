package loganalytics

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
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

func TestARMStateSurvivesSnapshot(t *testing.T) {
	ctx := context.Background()
	src := New(config.NewOptions())
	quota := 2.5

	meta := src.ARM().UpsertMeta("s/rg/ws", "/subscriptions/s/resourceGroups/rg/providers/Microsoft.OperationalInsights/workspaces/ws",
		"westus2", "", WorkspaceSettings{DailyQuotaGb: &quota})
	src.ARM().SetChild(&ChildResource{Workspace: "s/rg/ws", Kind: "savedSearches", Name: "q1", Properties: map[string]any{"query": "x"}})

	snap, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := New(config.NewOptions())
	if err := dst.Restore(ctx, snap); err != nil {
		t.Fatal(err)
	}

	got := dst.ARM().Meta("s/rg/ws", "ignored")
	if got.CustomerID != meta.CustomerID || got.SKU != defaultSKUName || got.Settings.DailyQuota() != quota || got.Location != "westus2" {
		t.Fatalf("meta after restore = %+v, want %+v", got, meta)
	}

	if c, ok := dst.ARM().Child("s/rg/ws", "savedSearches", "q1"); !ok || c.Properties["query"] != "x" {
		t.Fatalf("child after restore = %+v %v", c, ok)
	}

	dst.ARM().DeleteWorkspace("s/rg/ws")

	if got := dst.ARM().Children("s/rg/ws", "savedSearches"); len(got) != 0 {
		t.Fatalf("children after workspace delete = %d", len(got))
	}
}

func TestWorkspaceSettingsDefaults(t *testing.T) {
	var s WorkspaceSettings

	f := s.EffectiveFeatures()
	if f["enableLogAccessUsingOnlyResourcePermissions"] != true || s.DailyQuota() != noDailyQuota {
		t.Fatalf("defaults = %v %v", f, s.DailyQuota())
	}

	quota := 2.5
	s = WorkspaceSettings{Features: map[string]any{"enableLogAccessUsingOnlyResourcePermissions": false}, DailyQuotaGb: &quota}

	if s.EffectiveFeatures()["enableLogAccessUsingOnlyResourcePermissions"] != false || s.DailyQuota() != quota {
		t.Fatalf("overrides = %v %v", s.EffectiveFeatures(), s.DailyQuota())
	}

	if Access("") != accessEnabled || Access("Disabled") != "Disabled" {
		t.Fatal("Access default")
	}
}

func TestARMStateChildrenAndSKU(t *testing.T) {
	s := NewARMState()

	if s.SKU("ws") != "" {
		t.Fatal("SKU of a missing workspace")
	}

	s.SetChild(&ChildResource{Workspace: "ws", Kind: "savedSearches", Name: "q1"})
	s.SetChild(&ChildResource{Workspace: "ws", Kind: "savedSearches", Name: "q2"})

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
