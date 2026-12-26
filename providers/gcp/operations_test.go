package gcp_test

import (
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// TestFactoryBuildsOperations: the factory gives the registry the provider's
// clock, and its records are read through the operations API.
func TestFactoryBuildsOperations(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC))
	p := gcp.New(config.WithClock(clock))

	const (
		parent = "projects/p/locations/l"
		name   = parent + "/operations/op-1"
	)

	if _, err := p.Operations.Record(opdriver.Start{Name: name, Kind: opdriver.KindLRO, Parent: parent}); err != nil {
		t.Fatal(err)
	}

	op, err := p.Operations.GetOperation(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}

	if !op.Created.Equal(clock.Now()) {
		t.Errorf("Created = %v, want the provider clock's %v", op.Created, clock.Now())
	}
}
