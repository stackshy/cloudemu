package compute

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var _ driver.InstanceResolver = (*Mock)(nil)

func TestResolveInstance(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	launch := func(project string) string {
		t.Helper()

		run, err := m.RunInstances(scope.WithProject(ctx, project), driver.InstanceConfig{
			ImageID: "img", Tags: map[string]string{driver.GCPNameTag: "vm-1", gcpZoneTagKey: "us-central1-a"},
		}, 1)
		if err != nil {
			t.Fatal(err)
		}

		return run[0].ID
	}

	own, other := launch("test-project"), launch("p-b")

	for ref, want := range map[string]string{
		own:                     own,
		idgen.GCPNumericID(own): own,
		"projects/test-project/zones/us-central1-a/instances/vm-1":                                       own,
		"http://127.0.0.1:4569/compute/v1/projects/p-b/zones/us-central1-a/instances/vm-1":               other,
		"https://www.googleapis.com/compute/v1/projects/test-project/zones/us-central1-a/instances/vm-1": own,
	} {
		if got, err := m.ResolveInstance(ctx, ref); err != nil || got != want {
			t.Errorf("ResolveInstance(%q) = %q, %v, want %q", ref, got, err, want)
		}
	}

	// An instance made without a name or zone has no path, so "" matches none.
	if _, err := m.RunInstances(ctx, driver.InstanceConfig{ImageID: "img"}, 1); err != nil {
		t.Fatal(err)
	}

	for _, ref := range []string{
		"", "vm-1", "12345",
		"projects/test-project/zones/us-central1-b/instances/vm-1",
		"projects/p-c/zones/us-central1-a/instances/vm-1",
	} {
		if _, err := m.ResolveInstance(ctx, ref); !cerrors.IsNotFound(err) {
			t.Errorf("ResolveInstance(%q) err = %v, want NotFound", ref, err)
		}
	}
}
