package costmanagement

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/cost"
	"github.com/stackshy/cloudemu/v2/services/cost/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

type inventory struct {
	resources []resourcediscovery.Resource
	err       error
}

func (i inventory) ListAll(context.Context) ([]resourcediscovery.Resource, error) {
	return i.resources, i.err
}

func vm(name, group, region string) resourcediscovery.Resource {
	return resourcediscovery.Resource{
		Provider: resourcediscovery.ProviderAzure, Service: "compute", Type: "Instance", ID: name, Region: region,
		ARN: "/subscriptions/s/resourceGroups/" + group + "/providers/Microsoft.Compute/virtualMachines/" + name,
		SKU: "Standard_D2s_v3", State: "running",
	}
}

func newMock(resources ...resourcediscovery.Resource) *Mock {
	return New(inventory{resources: resources}, config.NewFakeClock(time.Date(2026, 3, 5, 13, 0, 0, 0, time.UTC)))
}

func query(t *testing.T, m *Mock, def *driver.QueryDefinition) *driver.QueryResult {
	t.Helper()

	res, err := m.QueryUsage(context.Background(), "/subscriptions/s", def)
	if err != nil {
		t.Fatalf("QueryUsage: %v", err)
	}

	return res
}

func TestQueryUsageGroupsAndScales(t *testing.T) {
	m := newMock(vm("a", "prod", "eastus"), vm("b", "prod", "eastus"), vm("c", "dev", "westus"))

	lines, total, err := cost.Estimate(context.Background(), m.inv)
	if err != nil || len(lines) != 3 || total <= 0 {
		t.Fatalf("estimate = %v, %v, %v, want three priced machines", lines, total, err)
	}

	one := total / 3
	perDay := 24.0 / 730

	for _, tc := range []struct {
		name    string
		def     driver.QueryDefinition
		columns []string
		rows    [][]any
	}{
		{"total", driver.QueryDefinition{}, []string{"Cost", "Currency"}, [][]any{{total, "USD"}}},
		{
			"aggregations in the order of their aliases",
			driver.QueryDefinition{Aggregation: map[string]driver.Aggregation{"b": {Name: "CostUSD"}, "a": {Name: "PreTaxCost"}, "c": {}}},
			[]string{"PreTaxCost", "CostUSD", "Cost", "Currency"}, [][]any{{total, total, total, "USD"}},
		},
		{
			"every dimension",
			driver.QueryDefinition{Grouping: []driver.Grouping{
				{Name: "ResourceGroupName"}, {Name: "ResourceLocation"}, {Name: "ResourceType"}, {Name: "ServiceName"}, {Name: "MeterId"}, {},
			}},
			[]string{"Cost", "ResourceGroupName", "ResourceLocation", "ResourceType", "ServiceName", "MeterId", "Currency"},
			[][]any{
				{one, "dev", "westus", "microsoft.compute/virtualmachines", "Virtual Machines", "", "USD"},
				{2 * one, "prod", "eastus", "microsoft.compute/virtualmachines", "Virtual Machines", "", "USD"},
			},
		},
		{
			"monthly", driver.QueryDefinition{Granularity: "Monthly"},
			[]string{"Cost", "BillingMonth", "Currency"}, [][]any{{total, "2026-03-01T00:00:00", "USD"}},
		},
		{
			"daily, grouped, custom period",
			driver.QueryDefinition{
				Granularity: "Daily", Timeframe: "Custom", From: "2026-01-31T00:00:00Z", To: "2026-02-01",
				Grouping: []driver.Grouping{{Name: "ResourceGroup"}},
			},
			[]string{"Cost", "ResourceGroup", "UsageDate", "Currency"},
			[][]any{
				{one * perDay, "dev", 20260131, "USD"}, {2 * one * perDay, "prod", 20260131, "USD"},
				{one * perDay, "dev", 20260201, "USD"}, {2 * one * perDay, "prod", 20260201, "USD"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := query(t, m, &tc.def)

			var columns []string
			for _, c := range res.Columns {
				columns = append(columns, c.Name)
			}

			if !reflect.DeepEqual(columns, tc.columns) {
				t.Errorf("columns = %v, want %v", columns, tc.columns)
			}

			if !sameRows(res.Rows, tc.rows) {
				t.Errorf("rows = %v, want %v", res.Rows, tc.rows)
			}
		})
	}
}

// sameRows compares costs with a tolerance, since they are sums of floats.
func sameRows(got, want [][]any) bool {
	if len(got) != len(want) {
		return false
	}

	for i := range got {
		if len(got[i]) != len(want[i]) {
			return false
		}

		for j := range got[i] {
			g, gok := got[i][j].(float64)
			w, wok := want[i][j].(float64)

			if gok && wok && math.Abs(g-w) < 1e-9 {
				continue
			}

			if got[i][j] != want[i][j] {
				return false
			}
		}
	}

	return true
}

func TestQueryUsageTimeframes(t *testing.T) {
	m := newMock(vm("a", "prod", "eastus"))

	for _, tc := range []struct {
		name        string
		def         driver.QueryDefinition
		days        int
		first, last int
	}{
		{"month to date", driver.QueryDefinition{Timeframe: "MonthToDate"}, 5, 20260301, 20260305},
		{"last month", driver.QueryDefinition{Timeframe: "TheLastMonth"}, 28, 20260201, 20260228},
		{"inverted period", driver.QueryDefinition{Timeframe: "Custom", From: "2026-02-02", To: "2026-02-01"}, 5, 20260301, 20260305},
		{"unreadable period", driver.QueryDefinition{Timeframe: "Custom", From: "yesterday"}, 5, 20260301, 20260305},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.def.Granularity = "Daily"

			rows := query(t, m, &tc.def).Rows
			if len(rows) != tc.days || rows[0][1] != tc.first || rows[len(rows)-1][1] != tc.last {
				t.Errorf("rows = %v, want %d days from %d to %d", rows, tc.days, tc.first, tc.last)
			}
		})
	}
}

func TestQueryUsageWithoutCosts(t *testing.T) {
	for _, gran := range []string{"", "Daily", "Monthly"} {
		if rows := query(t, newMock(), &driver.QueryDefinition{Granularity: gran}).Rows; rows == nil || len(rows) != 0 {
			t.Errorf("granularity %q: rows = %#v, want an empty list", gran, rows)
		}
	}

	broken := errors.New("inventory offline")
	m := New(inventory{err: broken}, config.NewFakeClock(time.Time{}))

	if _, err := m.QueryUsage(context.Background(), "", &driver.QueryDefinition{}); !errors.Is(err, broken) {
		t.Errorf("err = %v, want %v", err, broken)
	}
}
