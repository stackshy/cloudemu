package virtualmachines

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// TestTemplateVersionPerTemplate checks that versions count per template: a
// new template, in this mock or in another one, reports version 1, and so
// does a template created again after a delete.
func TestTemplateVersionPerTemplate(t *testing.T) {
	ctx := context.Background()
	m, other := newTestMock(), newTestMock()

	steps := []struct {
		name string
		m    *Mock
	}{
		{"a", m}, {"b", m}, {"a", other},
	}

	for _, s := range steps {
		tmpl, err := s.m.CreateLaunchTemplate(ctx, driver.LaunchTemplateConfig{Name: s.name})
		if err != nil {
			t.Fatalf("create %s: %v", s.name, err)
		}

		if tmpl.Version != 1 {
			t.Fatalf("create %s: version %d, want 1", s.name, tmpl.Version)
		}
	}

	if err := m.DeleteLaunchTemplate(ctx, "a"); err != nil {
		t.Fatalf("delete a: %v", err)
	}

	again, err := m.CreateLaunchTemplate(ctx, driver.LaunchTemplateConfig{Name: "a"})
	if err != nil {
		t.Fatalf("create a again: %v", err)
	}

	got, err := m.GetLaunchTemplate(ctx, "a")
	if err != nil {
		t.Fatalf("get a: %v", err)
	}

	if again.Version != 1 || got.Version != 1 {
		t.Fatalf("a after delete: create version %d, get version %d, want 1", again.Version, got.Version)
	}
}
