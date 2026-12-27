package monitor_test

import (
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/monitor/armmonitor"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestInsightsObserveChaos: a chaos rule on the insights driver reaches an
// armmonitor client that writes and reads an action group, and a rule on the
// monitoring driver reaches the Activity Log.
func TestInsightsObserveChaos(t *testing.T) {
	engine := chaos.New(config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)))
	t.Cleanup(engine.Stop)

	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloudemu.NewAzure(config.WithAzureSubscriptions("sub-1"), config.WithInterceptors(engine))))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, "sub-1", "rg-1")

	groups, err := armmonitor.NewActionGroupsClient("sub-1", sdkconfig.AzureCredential(), armClientOptions(ts))
	require.NoError(t, err)

	put := func(shortName string) error {
		_, err := groups.CreateOrUpdate(t.Context(), "rg-1", "ag", armmonitor.ActionGroupResource{
			Location:   to.Ptr("global"),
			Properties: &armmonitor.ActionGroup{GroupShortName: to.Ptr(shortName), Enabled: to.Ptr(true)},
		}, nil)

		return err
	}
	get := func() (string, error) {
		got, err := groups.Get(t.Context(), "rg-1", "ag", nil)
		if err != nil {
			return "", err
		}

		return *got.Properties.GroupShortName, nil
	}

	require.NoError(t, put("before"))

	fault := func(service, operation string) *chaos.Active {
		return engine.Apply(chaos.ProbabilisticFailure(service, operation, errors.New("boom"), 1, time.Hour))
	}

	rule := fault("insights", "CreateOrUpdateResource")
	require.ErrorContains(t, put("after"), "boom", "a write under a certain insights fault")
	rule.Stop()

	name, err := get()
	require.NoError(t, err)
	require.Equal(t, "before", name, "a write that failed must not be stored")

	rule = fault("insights", "GetResource")
	_, err = get()
	require.ErrorContains(t, err, "boom", "a read under a certain insights fault")
	rule.Stop()

	logs, err := armmonitor.NewActivityLogsClient("sub-1", sdkconfig.AzureCredential(), armClientOptions(ts))
	require.NoError(t, err)

	list := func() error {
		_, err := logs.NewListPager("resourceGroupName eq 'rg-1'", nil).NextPage(t.Context())

		return err
	}

	require.NoError(t, list())

	rule = fault("monitoring", "ListActivityLogEvents")
	require.ErrorContains(t, list(), "boom", "the Activity Log under a certain monitoring fault")
	rule.Stop()
}
