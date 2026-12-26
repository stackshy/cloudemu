package oci_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/providers/oci"
)

// TestTickOrder pins that no OCI service does time-driven work yet: one that
// starts to is found by lifecycle.Discover and gets its place here.
func TestTickOrder(t *testing.T) {
	if got := oci.New().Tickables(); len(got) != 0 {
		t.Fatalf("Tickables() = %v, want none", got)
	}
}
