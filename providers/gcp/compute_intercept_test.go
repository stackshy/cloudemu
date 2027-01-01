package gcp_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// TestComputeEngineOperationsRunTheInterceptorChain: a recorder sees, and an
// injected error stops, a read and a write of the instance templates, the
// managed instance groups and the project settings.
func TestComputeEngineOperationsRunTheInterceptorChain(t *testing.T) {
	ctx := t.Context()
	spy := &drivertest.Spy{}
	api := gcp.New(config.WithInterceptors(spy)).GCE

	const zone = "us-central1-a"

	calls := []struct {
		op   string
		call func() error
	}{
		{"CreateInstanceTemplateGCP", func() error { return api.CreateInstanceTemplateGCP(ctx, driver.GCPInstanceTemplate{Name: "it"}) }},
		{"GetInstanceTemplateGCP", func() error { _, err := api.GetInstanceTemplateGCP(ctx, "", "", "it"); return err }},
		{"ListInstanceTemplatesGCP", func() error { _, err := api.ListInstanceTemplatesGCP(ctx, "", ""); return err }},
		{"AllInstanceTemplatesGCP", func() error { _, err := api.AllInstanceTemplatesGCP(ctx, ""); return err }},
		{"CreateInstanceGroupManagerGCP", func() error {
			return api.CreateInstanceGroupManagerGCP(ctx, driver.GCPInstanceGroupManager{Name: "mig", Zone: zone, InstanceTemplate: "it"})
		}},
		{"GetInstanceGroupManagerGCP", func() error { _, err := api.GetInstanceGroupManagerGCP(ctx, "", zone, "mig"); return err }},
		{"ListInstanceGroupManagersGCP", func() error { _, err := api.ListInstanceGroupManagersGCP(ctx, "", zone); return err }},
		{"AllInstanceGroupManagersGCP", func() error { _, err := api.AllInstanceGroupManagersGCP(ctx, ""); return err }},
		{"SetDefaultNetworkTierGCP", func() error { return api.SetDefaultNetworkTierGCP(ctx, "p", "STANDARD") }},
		{"GetProjectSettingsGCP", func() error { _, err := api.GetProjectSettingsGCP(ctx, "p"); return err }},
	}

	for _, tc := range calls {
		spy.Take()

		if err := tc.call(); err != nil {
			t.Fatalf("%s: %v", tc.op, err)
		}

		if seen := spy.Take(); len(seen) != 1 || seen[0] != tc.op {
			t.Errorf("%s: the recorder saw %v", tc.op, seen)
		}

		spy.Fail(tc.op, cerrors.New(cerrors.Unavailable, "injected"))

		if err := tc.call(); cerrors.GetCode(err) != cerrors.Unavailable {
			t.Errorf("%s under an injected error = %v, want Unavailable", tc.op, err)
		}

		spy.Fail(tc.op, nil)
	}
}
