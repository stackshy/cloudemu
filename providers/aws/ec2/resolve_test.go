package ec2

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var _ driver.InstanceResolver = (*Mock)(nil)

func TestResolveInstance(t *testing.T) {
	m := newTestMock()

	run, err := m.RunInstances(t.Context(), defaultConfig(), 1)
	if err != nil {
		t.Fatal(err)
	}

	id := run[0].ID
	if got, err := m.ResolveInstance(t.Context(), id); err != nil || got != id {
		t.Fatalf("ResolveInstance(%s) = %q, %v", id, got, err)
	}

	for _, ref := range []string{"", "i-missing"} {
		if _, err := m.ResolveInstance(t.Context(), ref); !cerrors.IsNotFound(err) {
			t.Errorf("ResolveInstance(%q) err = %v, want NotFound", ref, err)
		}
	}
}
