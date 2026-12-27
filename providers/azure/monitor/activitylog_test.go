package monitor

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRecordAndListActivityLog verifies events are recorded newest-first and
// filtered by resource group.
func TestRecordAndListActivityLog(t *testing.T) {
	m, _ := newTestMock()

	m.RecordActivityLogEvent(&driver.ActivityLogEvent{
		OperationName: "Microsoft.Network/virtualNetworks/write", ResourceGroup: "rg-a",
	})
	m.RecordActivityLogEvent(&driver.ActivityLogEvent{
		OperationName: "Microsoft.Compute/virtualMachines/write", ResourceGroup: "rg-b",
	})

	all, err := m.ListActivityLogEvents(t.Context(), driver.ActivityLogQuery{})
	require.NoError(t, err)
	require.Len(t, all, 2)

	// Newest first: the compute event was recorded last.
	assert.Equal(t, "Microsoft.Compute/virtualMachines/write", all[0].OperationName)
	// Recorder stamps id, correlation id, timestamp, and defaults.
	assert.NotEmpty(t, all[0].EventID)
	assert.NotEmpty(t, all[0].CorrelationID)
	assert.Equal(t, "Succeeded", all[0].Status)
	assert.False(t, all[0].EventTimestamp.IsZero())

	filtered, err := m.ListActivityLogEvents(t.Context(), driver.ActivityLogQuery{ResourceGroup: "rg-a"})
	require.NoError(t, err)
	require.Len(t, filtered, 1)
	assert.Equal(t, "rg-a", filtered[0].ResourceGroup)
}

// TestActivityLogNilEventIgnored verifies a nil event is a safe no-op.
func TestActivityLogNilEventIgnored(t *testing.T) {
	m, _ := newTestMock()
	m.RecordActivityLogEvent(nil)

	events, err := m.ListActivityLogEvents(t.Context(), driver.ActivityLogQuery{})
	require.NoError(t, err)
	assert.Empty(t, events)
}

// published collects what the monitor hands to Event Grid, with the delivery
// depth of each call.
type published struct {
	ops    []*ebdriver.ResourceOperation
	depths []int
}

func (p *published) PublishResourceEvents(ctx context.Context, op *ebdriver.ResourceOperation) error {
	p.ops, p.depths = append(p.ops, op), append(p.depths, recursionguard.Depth(ctx))

	return nil
}

// TestForwardsResourceEvents: an operation that succeeded reaches Event Grid
// with the correlation id of its Activity Log event. One that started or
// failed does not.
func TestForwardsResourceEvents(t *testing.T) {
	m, _ := newTestMock()

	var got published

	m.SetResourceEventPublisher(&got)

	for _, status := range []string{driver.ActivityStarted, driver.ActivityFailed, driver.ActivitySucceeded} {
		m.RecordActivityLogEvent(&driver.ActivityLogEvent{
			OperationName: "Microsoft.Network/virtualNetworks/write", Status: status,
			ResourceID:       "/subscriptions/s/resourceGroups/rg/providers/Microsoft.Network/virtualNetworks/v",
			ResourceProvider: "Microsoft.Network", ResourceGroup: "rg", SubscriptionID: "s",
			HTTPRequest:   driver.ActivityHTTPRequest{ClientRequestID: "c", ClientIPAddress: "127.0.0.1", Method: "PUT", URI: "/u"},
			DeliveryDepth: 3,
		})
	}

	log, err := m.ListActivityLogEvents(t.Context(), driver.ActivityLogQuery{})
	require.NoError(t, err)
	require.Len(t, log, 3)
	require.Len(t, got.ops, 1)

	assert.Equal(t, &ebdriver.ResourceOperation{
		Subscription: "s", ResourceGroup: "rg", Provider: "Microsoft.Network",
		ResourceURI:   "/subscriptions/s/resourceGroups/rg/providers/Microsoft.Network/virtualNetworks/v",
		Name:          "Microsoft.Network/virtualNetworks/write",
		CorrelationID: log[0].CorrelationID,
		HTTP:          ebdriver.ResourceOperationRequest{ClientRequestID: "c", ClientIPAddress: "127.0.0.1", Method: "PUT", URL: "/u"},
	}, got.ops[0])
	assert.Equal(t, []int{3}, got.depths)
}
