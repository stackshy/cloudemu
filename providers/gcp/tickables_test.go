package gcp_test

import (
	"slices"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
)

// TestTickOrder checks the serve ticker reaches Pub/Sub and Cloud Monitoring,
// in that order: an alert policy sees the subscription gauges published in the
// same tick. Resource Manager purges deleted projects last.
func TestTickOrder(t *testing.T) {
	p := gcp.New()

	want := []config.Tickable{p.PubSub, p.CloudMonitoring, p.ResourceManager}
	if got := p.Tickables(); !slices.Equal(got, want) {
		t.Fatalf("Tickables() = %v, want %v", got, want)
	}
}
