package virtualmachines_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestInstanceViewTimeFollowsClock: the patch assessment a VM reports starts at
// the provider clock time, not the wall clock.
func TestInstanceViewTimeFollowsClock(t *testing.T) {
	now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	fc := config.NewFakeClock(now)
	cloudP := cloudemu.NewAzure(config.WithClock(fc))
	seedNICs(t, cloudP.VNet, "nic-clockvm")

	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{
		VirtualMachines: cloudP.VirtualMachines, Operations: cloudP.Operations, Clock: fc,
	}))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, "sub-1", "rg-1")

	c := newSDKClient(t, ts)
	ctx := context.Background()

	opsCreate(t, c, "clockvm", opsVMBody("", armcompute.OperatingSystemTypesLinux))

	fc.Advance(time.Hour)

	ap, err := c.BeginAssessPatches(ctx, "rg-1", "clockvm", nil)
	if err != nil {
		t.Fatalf("BeginAssessPatches: %v", err)
	}

	res, err := ap.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: 1})
	if err != nil {
		t.Fatalf("PollUntilDone: %v", err)
	}

	want := now.Add(time.Hour)
	if res.StartDateTime == nil || !res.StartDateTime.Equal(want) {
		t.Fatalf("StartDateTime = %v, want %v", res.StartDateTime, want)
	}
}
