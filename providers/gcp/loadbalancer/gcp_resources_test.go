package loadbalancer

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// TestPutGCPResourceUsesClock: an opaque resource, a backend service (target
// group) and a forwarding rule (load balancer) are stamped with the provider
// clock's time, whatever creation time the caller sent.
func TestPutGCPResourceUsesClock(t *testing.T) {
	ctx := context.Background()
	clk := config.NewFakeClock(time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clk), config.WithRegion("us-central1"), config.WithProjectID("test-project")))

	requireNoError(t, m.PutGCPResource(ctx, driver.GCPResource{
		Collection: collHealthChecks, Scope: scopeGlobal, Name: "hc", CreationTimestamp: "1999-01-01T00:00:00Z",
		Body: map[string]any{fieldType: protoTCP},
	}))

	res, err := m.GetGCPResource(ctx, collHealthChecks, scopeGlobal, "hc")
	requireNoError(t, err)

	if res.CreationTimestamp != "2024-05-06T07:08:09Z" {
		t.Errorf("CreationTimestamp = %q, want the provider clock", res.CreationTimestamp)
	}

	clk.Advance(time.Hour)

	tg, err := m.CreateTargetGroup(ctx, driver.TargetGroupConfig{Name: "bs", Protocol: "HTTP", Port: 80})
	requireNoError(t, err)

	if want := clk.Now(); !tg.CreatedTime.Equal(want) {
		t.Errorf("target group CreatedTime = %v, want %v", tg.CreatedTime, want)
	}

	lb, err := m.CreateLoadBalancer(ctx, driver.LBConfig{Name: "fr"})
	requireNoError(t, err)

	if want := clk.Now(); !lb.CreatedTime.Equal(want) {
		t.Errorf("load balancer CreatedTime = %v, want %v", lb.CreatedTime, want)
	}
}
