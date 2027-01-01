package virtualmachines

import (
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestCreateDiskOperation: a managed disk PUT is accepted with one URL in both
// headers, in the subscription of the request.
func TestCreateDiskOperation(t *testing.T) {
	m := New(config.NewOptions())
	ctx := scope.WithSubscription(t.Context(), "Sub-1")

	disk, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 8})
	if err != nil {
		t.Fatal(err)
	}

	s, ok := m.createVolumeOperation(ctx, driver.VolumeConfig{}, disk)
	if !ok || s.Target != disk.ID || s.Type != "createOrUpdate" || s.Parent != "sub-1" {
		t.Errorf("start = %+v, %v", s, ok)
	}

	if !strings.HasPrefix(s.ResultPath, "/subscriptions/Sub-1/providers/Microsoft.Compute/locations/eastus/operationStatuses/") {
		t.Errorf("result path = %q", s.ResultPath)
	}

	if s.Name != strings.ToLower(s.ResultPath) {
		t.Errorf("name = %q, want the path %q in lower case", s.Name, s.ResultPath)
	}
}
