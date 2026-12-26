package oci_test

import (
	"slices"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/oci"
)

// TestTickOrder checks the serve ticker reaches Monitoring, so due alarms are
// evaluated without a read.
func TestTickOrder(t *testing.T) {
	p := oci.New()

	want := []config.Tickable{p.Monitoring}
	if got := p.Tickables(); !slices.Equal(got, want) {
		t.Fatalf("Tickables() = %v, want %v", got, want)
	}
}
