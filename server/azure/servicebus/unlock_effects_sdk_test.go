package servicebus_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestUnlockEffectsSDK checks that the metric of a sent message is there when
// the reply is.
func TestUnlockEffectsSDK(t *testing.T) {
	cloud := cloudemu.NewAzure()
	ts := httptest.NewServer(azureserver.New(azureserver.Drivers{ServiceBus: cloud.ServiceBus}))
	t.Cleanup(ts.Close)
	seedNamespace(t, ts)
	mustPut(t, ts, queueURL("q1"), `{}`)
	mustSend(t, ts, "q1", nil)

	ctx := context.Background()
	metrics, err := cloud.Monitor.ListMetrics(ctx, "Microsoft.ServiceBus/namespaces")
	require.NoError(t, err)
	require.Contains(t, metrics, "IncomingMessages")
}
