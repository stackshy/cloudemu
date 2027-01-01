package loganalytics

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func isolationWorkspace(t *testing.T, m *Mock, settings driver.WorkspaceSettings) {
	t.Helper()

	cfg := driver.WorkspaceConfig{Settings: settings, Location: "eastus"}
	cfg.Name = "ws-one"
	cfg.Scope = scope.Scope{Subscription: "sub", ResourceGroup: "rg"}

	if _, _, err := m.CreateOrUpdateWorkspace(context.Background(), &cfg); err != nil {
		t.Fatalf("create: %v", err)
	}
}

func TestWorkspaceSettingsAreCopies(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())
	quota, cmk := 2.5, false
	isolationWorkspace(t, m, driver.WorkspaceSettings{DailyQuotaGb: &quota, ForceCmk: &cmk})

	quota, cmk = 100, true

	got, err := m.GetWorkspace(ctx, "sub", "rg", "ws-one")
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	*got.Meta.Settings.DailyQuotaGb, *got.Meta.Settings.ForceCmk = 100, true

	got, err = m.GetWorkspace(ctx, "sub", "rg", "ws-one")
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if *got.Meta.Settings.DailyQuotaGb != 2.5 || *got.Meta.Settings.ForceCmk {
		t.Errorf("stored settings changed: quota %v, forceCmk %v", *got.Meta.Settings.DailyQuotaGb, *got.Meta.Settings.ForceCmk)
	}
}

// A delete waits for a running update, so the update cannot save the metadata
// of a deleted workspace.
func TestDeleteWorkspaceWaitsForWriters(t *testing.T) {
	m := New(config.NewOptions())
	isolationWorkspace(t, m, driver.WorkspaceSettings{})

	m.arm.writeMu.Lock()

	started, done := make(chan struct{}), make(chan error, 1)

	go func() {
		close(started)
		done <- m.DeleteWorkspace(context.Background(), "sub", "rg", "ws-one")
	}()

	<-started

	select {
	case <-done:
		m.arm.writeMu.Unlock()
		t.Fatal("delete ran while a write held the workspace settings")
	case <-time.After(100 * time.Millisecond):
		m.arm.writeMu.Unlock()
	}

	if err := <-done; err != nil {
		t.Fatalf("delete: %v", err)
	}
}
