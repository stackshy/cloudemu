package loganalytics

import (
	"context"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestUpdateWorkspace(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())
	at := scope.Scope{Subscription: "sub", ResourceGroup: "rg"}
	input := func() *driver.WorkspaceConfig {
		return &driver.WorkspaceConfig{LogGroupConfig: driver.LogGroupConfig{Name: "ws-one", Scope: at}}
	}

	_, err := m.UpdateWorkspace(ctx, input())
	if !cerrors.IsNotFound(err) {
		t.Fatalf("update of a missing workspace: got %v, want NotFound", err)
	}

	create := input()
	create.Location = "westeurope"
	create.Tags = map[string]string{"a": "1"}
	create.Settings = driver.WorkspaceSettings{QueryAccess: "Disabled", Features: map[string]any{"x": true}}

	if _, _, err = m.CreateOrUpdateWorkspace(ctx, create); err != nil {
		t.Fatalf("create: %v", err)
	}

	patch := input()
	patch.RetentionDays = 90
	patch.Location = "westus" // a PATCH has no location, so it moves nothing

	got, err := m.UpdateWorkspace(ctx, patch)
	if err != nil {
		t.Fatalf("update: %v", err)
	}

	if got.RetentionDays != 90 || got.Tags["a"] != "1" || got.Meta.Location != "westeurope" ||
		got.Meta.Settings.QueryAccess != "Disabled" || got.Meta.Settings.Features["x"] != true {
		t.Fatalf("update lost or missed a value: %+v", got)
	}

	bad := input()
	bad.RetentionDays = 5

	if _, err = m.UpdateWorkspace(ctx, bad); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("retention of 5 days: got %v, want InvalidArgument", err)
	}

	tags := input()
	tags.Tags = map[string]string{}

	got, err = m.UpdateWorkspace(ctx, tags)
	if err != nil || len(got.Tags) != 0 || got.RetentionDays != 90 {
		t.Fatalf("an empty tag map must clear the tags: %+v, %v", got, err)
	}
}

// Two PATCH calls at once that change different settings must both land.
func TestUpdateWorkspaceConcurrent(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())
	at := scope.Scope{Subscription: "sub", ResourceGroup: "rg"}
	input := func(s driver.WorkspaceSettings) *driver.WorkspaceConfig {
		return &driver.WorkspaceConfig{LogGroupConfig: driver.LogGroupConfig{Name: "ws-one", Scope: at}, Location: "eastus", Settings: s}
	}

	for range 100 {
		if _, _, err := m.CreateOrUpdateWorkspace(ctx, input(driver.WorkspaceSettings{})); err != nil {
			t.Fatalf("reset: %v", err)
		}

		var wg sync.WaitGroup

		for _, patch := range []driver.WorkspaceSettings{{QueryAccess: "Disabled"}, {IngestionAccess: "Disabled"}} {
			wg.Go(func() {
				if _, err := m.UpdateWorkspace(ctx, input(patch)); err != nil {
					t.Errorf("update: %v", err)
				}
			})
		}

		wg.Wait()

		got, err := m.GetWorkspace(ctx, "sub", "rg", "ws-one")
		if err != nil {
			t.Fatalf("get: %v", err)
		}

		if s := got.Meta.Settings; s.QueryAccess != "Disabled" || s.IngestionAccess != "Disabled" {
			t.Fatalf("a change was lost: %+v", s)
		}
	}
}
