package gcp_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
)

// TestTickablesRegistersCloudMonitoring checks the serve ticker reaches Cloud
// Monitoring, so due alert policies are evaluated without a read.
func TestTickablesRegistersCloudMonitoring(t *testing.T) {
	p := gcp.New()

	got := p.Tickables()
	if len(got) != 2 || got[0] != config.Tickable(p.CloudMonitoring) || got[1] != config.Tickable(p.PubSub) {
		t.Fatalf("Tickables() = %v, want this provider's CloudMonitoring and PubSub", got)
	}
}
