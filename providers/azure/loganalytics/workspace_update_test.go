package loganalytics

import (
	"context"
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
		return &driver.WorkspaceConfig{LogGroupConfig: driver.LogGroupConfig{Name: "ws", Scope: at}}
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
