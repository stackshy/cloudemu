package gcp_test

import (
	"testing"
	"time"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestDriversFromSetsClock: DriversFrom hands the server the provider's clock,
// so gates and handlers follow a FakeClock the provider was built with.
func TestDriversFromSetsClock(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))

	if got := gcpserver.DriversFrom(cloudemu.NewGCP(config.WithClock(fc))).Clock; got != config.Clock(fc) {
		t.Fatalf("DriversFrom(p).Clock = %v, want the provider's FakeClock", got)
	}
}
