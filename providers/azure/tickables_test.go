package azure_test

import (
	"slices"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/azure"
)

// TestTickOrder checks the serve ticker reaches Azure Monitor, so due alert
// rules are evaluated without a read.
func TestTickOrder(t *testing.T) {
	p := azure.New()

	want := []config.Tickable{p.Monitor}
	if got := p.Tickables(); !slices.Equal(got, want) {
		t.Fatalf("Tickables() = %v, want %v", got, want)
	}
}
