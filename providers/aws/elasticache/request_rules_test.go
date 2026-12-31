package elasticache

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

func TestRequestRules(t *testing.T) {
	m, clock := newTestMock()
	ctx := context.Background()

	events := func(f cachedriver.EventFilter) func() error {
		return func() error {
			_, err := m.DescribeEvents(ctx, &f)

			return err
		}
	}

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "event source", Message: "Invalid value for SourceType: disk", Call: events(cachedriver.EventFilter{SourceType: "disk"})},
		{Name: "event times", Reason: cachedriver.FaultInvalidParameterValue, Message: "StartTime must be before EndTime",
			Call: events(cachedriver.EventFilter{Start: clock.Now(), End: clock.Now().Add(-time.Hour)})},
		{Name: "failover shard", Reason: cachedriver.FaultInvalidParameterValue, Message: "NodeGroupId is required", Call: func() error {
			_, err := m.TestFailover(ctx, "none", "")

			return err
		}},
	})
}
