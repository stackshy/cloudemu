package costmanagement_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/costmanagement/armcostmanagement"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// TestQueryUsage_DailyBucketsPerDay proves a Daily MonthToDate query returns one
// row per day in the month-to-date period (not a single monthly row stamped
// today), each carrying a pro-rated per-day cost, and that the per-day costs sum
// to approximately the monthly figure the same estate reports, the AWS Cost
// Explorer convention.
func TestQueryUsage_DailyBucketsPerDay(t *testing.T) {
	client := newCostClient(t)

	now := time.Now().UTC()
	wantDays := now.Day() // MonthToDate: first of month .. today, inclusive.

	daily, err := client.Usage(context.Background(), subscriptionScope, armcostmanagement.QueryDefinition{
		Type:      to.Ptr(armcostmanagement.ExportTypeActualCost),
		Timeframe: to.Ptr(armcostmanagement.TimeframeTypeMonthToDate),
		Dataset: &armcostmanagement.QueryDataset{
			Granularity: to.Ptr(armcostmanagement.GranularityTypeDaily),
			Aggregation: sumAggregation(),
		},
	}, nil)
	require.NoError(t, err)
	require.NotNil(t, daily.Properties)

	cols := daily.Properties.Columns
	rows := daily.Properties.Rows

	costIdx := columnIndex(cols, "Cost")
	dateIdx := columnIndex(cols, "UsageDate")
	require.GreaterOrEqual(t, costIdx, 0, "missing Cost column")
	require.GreaterOrEqual(t, dateIdx, 0, "Daily query must add a UsageDate column")

	require.Len(t, rows, wantDays, "ungrouped Daily query returns one row per day in the period")

	// Each row is a positive per-day cost stamped with a distinct yyyymmdd date
	// inside the current month; together the days cover the contiguous 1..today
	// range.
	seenDays := map[int]bool{}

	var dailySum float64

	for _, row := range rows {
		c, ok := row[costIdx].(float64)
		require.True(t, ok, "cost is %T, want number", row[costIdx])
		assert.Positive(t, c, "each day carries a positive pro-rated cost")

		dailySum += c

		ymd, ok := row[dateIdx].(float64)
		require.True(t, ok, "UsageDate is %T, want number", row[dateIdx])

		assert.Equal(t, now.Year(), int(ymd)/10000)
		assert.Equal(t, int(now.Month()), (int(ymd)/100)%100)
		seenDays[int(ymd)%100] = true
	}

	for d := 1; d <= wantDays; d++ {
		assert.True(t, seenDays[d], "missing a row for day %d of the period", d)
	}

	// The per-day rows sum to ~= the monthly figure (24h/730h per day summed over
	// the days of the period, matching AWS Cost Explorer's convention).
	monthly := aggregateMonthly(t, client)
	perDay := monthly * 24.0 / 730.0
	assert.InDelta(t, perDay*float64(wantDays), dailySum, 1e-6,
		"daily rows must sum to the pro-rated monthly figure")
}

// TestQueryUsage_DailyCustomTimeframe proves a Daily query over a Custom
// timeframe with explicit from/to dates buckets one pro-rated row per day across
// exactly that window: a deterministic check with no dependence on the wall
// clock (unlike MonthToDate).
func TestQueryUsage_DailyCustomTimeframe(t *testing.T) {
	client := newCostClient(t)

	fromDate := time.Date(2024, time.March, 10, 0, 0, 0, 0, time.UTC)
	toDate := time.Date(2024, time.March, 14, 0, 0, 0, 0, time.UTC)
	const wantDays = 5 // 10, 11, 12, 13, 14 inclusive

	resp, err := client.Usage(context.Background(), subscriptionScope, armcostmanagement.QueryDefinition{
		Type:       to.Ptr(armcostmanagement.ExportTypeActualCost),
		Timeframe:  to.Ptr(armcostmanagement.TimeframeTypeCustom),
		TimePeriod: &armcostmanagement.QueryTimePeriod{From: &fromDate, To: &toDate},
		Dataset: &armcostmanagement.QueryDataset{
			Granularity: to.Ptr(armcostmanagement.GranularityTypeDaily),
			Aggregation: sumAggregation(),
		},
	}, nil)
	require.NoError(t, err)
	require.NotNil(t, resp.Properties)

	costIdx := columnIndex(resp.Properties.Columns, "Cost")
	dateIdx := columnIndex(resp.Properties.Columns, "UsageDate")
	require.GreaterOrEqual(t, costIdx, 0)
	require.GreaterOrEqual(t, dateIdx, 0)

	rows := resp.Properties.Rows
	require.Len(t, rows, wantDays, "Custom [10..14 March] Daily query returns one row per day")

	wantYMD := []int{20240310, 20240311, 20240312, 20240313, 20240314}
	for i, row := range rows {
		c, ok := row[costIdx].(float64)
		require.True(t, ok)
		assert.Positive(t, c)

		ymd, ok := row[dateIdx].(float64)
		require.True(t, ok)
		assert.Equal(t, wantYMD[i], int(ymd), "row %d date", i)
	}
}

// TestQueryUsage_DailyTheLastMonth proves a Daily query over the TheLastMonth
// timeframe buckets one row per day across the whole previous calendar month.
func TestQueryUsage_DailyTheLastMonth(t *testing.T) {
	client := newCostClient(t)

	now := time.Now().UTC()
	firstThis := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	lastMonthEnd := firstThis.AddDate(0, 0, -1)
	wantDays := lastMonthEnd.Day() // days in the previous calendar month

	resp, err := client.Usage(context.Background(), subscriptionScope, armcostmanagement.QueryDefinition{
		Type:      to.Ptr(armcostmanagement.ExportTypeActualCost),
		Timeframe: to.Ptr(armcostmanagement.TimeframeTypeTheLastMonth),
		Dataset: &armcostmanagement.QueryDataset{
			Granularity: to.Ptr(armcostmanagement.GranularityTypeDaily),
			Aggregation: sumAggregation(),
		},
	}, nil)
	require.NoError(t, err)
	require.NotNil(t, resp.Properties)

	dateIdx := columnIndex(resp.Properties.Columns, "UsageDate")
	require.GreaterOrEqual(t, dateIdx, 0)

	rows := resp.Properties.Rows
	require.Len(t, rows, wantDays, "TheLastMonth Daily query returns one row per day of the previous month")

	// Every row lands in the previous calendar month.
	wantYear, wantMonth := lastMonthEnd.Year(), int(lastMonthEnd.Month())
	for _, row := range rows {
		ymd, ok := row[dateIdx].(float64)
		require.True(t, ok)
		assert.Equal(t, wantYear, int(ymd)/10000)
		assert.Equal(t, wantMonth, (int(ymd)/100)%100)
	}
}

// aggregateMonthly returns the full monthly total the seeded estate reports
// through an ungrouped, non-granular query (a single aggregate row over the
// period).
func aggregateMonthly(t *testing.T, client *armcostmanagement.QueryClient) float64 {
	t.Helper()

	resp, err := client.Usage(context.Background(), subscriptionScope, armcostmanagement.QueryDefinition{
		Type:      to.Ptr(armcostmanagement.ExportTypeActualCost),
		Timeframe: to.Ptr(armcostmanagement.TimeframeTypeMonthToDate),
		Dataset:   &armcostmanagement.QueryDataset{Aggregation: sumAggregation()},
	}, nil)
	require.NoError(t, err)
	require.NotNil(t, resp.Properties)
	require.Len(t, resp.Properties.Rows, 1, "non-granular query stays a single aggregate row")

	costIdx := columnIndex(resp.Properties.Columns, "Cost")
	total, ok := resp.Properties.Rows[0][costIdx].(float64)
	require.True(t, ok)

	return total
}

// costQueryResponse is the subset of the Cost Management query response the raw
// Monthly test reads. The typed armcostmanagement SDK's query GranularityType
// only models "Daily", so the Monthly path is exercised with a raw JSON POST.
type costQueryResponse struct {
	Properties struct {
		Columns []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"columns"`
		Rows [][]any `json:"rows"`
	} `json:"properties"`
}

// TestQueryUsage_MonthlyStaysSingleRow proves the Monthly granularity path is
// unchanged: one aggregate row for the period, carrying a BillingMonth date
// column (not one row per day). Sent as raw JSON because the query SDK cannot
// express a Monthly granularity.
func TestQueryUsage_MonthlyStaysSingleRow(t *testing.T) {
	url := newCostServerURL(t)

	body := `{"type":"ActualCost","timeframe":"MonthToDate",` +
		`"dataset":{"granularity":"Monthly","aggregation":{"totalCost":{"name":"Cost","function":"Sum"}}}}`

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost,
		sdkconfig.WithAPIVersion(url+"/"+subscriptionScope+"/providers/Microsoft.CostManagement/query", "2021-10-01"),
		bytes.NewBufferString(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var out costQueryResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))

	require.Len(t, out.Properties.Rows, 1, "Monthly granularity stays one row per period")

	var hasBillingMonth bool
	for _, c := range out.Properties.Columns {
		if c.Name == "BillingMonth" {
			hasBillingMonth = true
		}
	}

	assert.True(t, hasBillingMonth, "Monthly query carries a BillingMonth column, got %+v", out.Properties.Columns)
}

// newCostServerURL seeds the same estate as newCostClient and returns the raw
// base URL of an in-process cloudemu server over it, for tests that POST a query
// body the typed SDK cannot express.
func newCostServerURL(t *testing.T) string {
	t.Helper()

	ctx := context.Background()
	cloudP := cloudemu.NewAzure()

	_, err := cloudP.VirtualMachines.RunInstances(ctx, computedriver.InstanceConfig{
		InstanceType: "Standard_D2s_v3", OSType: "Linux",
	}, 2)
	require.NoError(t, err)

	_, err = cloudP.VNet.AllocateAddress(ctx, netdriver.ElasticIPConfig{})
	require.NoError(t, err)

	srv := azureserver.New(azureserver.Drivers{
		VirtualMachines: cloudP.VirtualMachines,
		Network:         cloudP.VNet,
		CostManagement:  cloudP.CostManagement,
		SubscriptionID:  "123456789012",
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	return ts.URL
}
