package costmanagement_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/costmanagement/armcostmanagement"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// TestQueryDateRangeFollowsClock: a MonthToDate Daily query spans the first of
// the clock's month to the clock's day, and a Monthly query stamps the clock's
// month.
func TestQueryDateRangeFollowsClock(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2023, 2, 5, 10, 0, 0, 0, time.UTC))
	cloudP := cloudemu.NewAzure(config.WithClock(fc))

	_, err := cloudP.VirtualMachines.RunInstances(context.Background(), computedriver.InstanceConfig{
		InstanceType: "Standard_D2s_v3", OSType: "Linux",
	}, 1)
	require.NoError(t, err)

	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{
		VirtualMachines: cloudP.VirtualMachines, ResourceDiscovery: cloudP.ResourceDiscovery,
		SubscriptionID: "123456789012", Clock: fc,
	}))
	t.Cleanup(ts.Close)

	client, err := armcostmanagement.NewQueryClient(sdkconfig.AzureCredential(), sdkconfig.AzureClientOptions(ts.URL, ts.Client()))
	require.NoError(t, err)

	query := func(gran armcostmanagement.GranularityType) [][]any {
		resp, qerr := client.Usage(context.Background(), subscriptionScope, armcostmanagement.QueryDefinition{
			Type:      to.Ptr(armcostmanagement.ExportTypeActualCost),
			Timeframe: to.Ptr(armcostmanagement.TimeframeTypeMonthToDate),
			Dataset:   &armcostmanagement.QueryDataset{Granularity: to.Ptr(gran), Aggregation: sumAggregation()},
		}, nil)
		require.NoError(t, qerr)

		return resp.Properties.Rows
	}

	daily := query(armcostmanagement.GranularityTypeDaily)
	require.Len(t, daily, 5)

	var days []float64
	for _, row := range daily {
		days = append(days, row[1].(float64))
	}

	assert.Equal(t, []float64{20230201, 20230202, 20230203, 20230204, 20230205}, days)

	monthly := query(armcostmanagement.GranularityType("Monthly"))
	require.Len(t, monthly, 1)
	assert.Equal(t, "2023-02-01T00:00:00", monthly[0][1])
}
