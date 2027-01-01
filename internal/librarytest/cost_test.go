package librarytest

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/cost"
	costdriver "github.com/stackshy/cloudemu/v2/services/cost/driver"
)

// Feature: Cost Simulation Tests
func TestCostTracker(t *testing.T) {
	tracker := cost.New()

	// Simulate some cloud operations
	tracker.Record("compute", "RunInstances", 3)
	tracker.Record("storage", "PutObject", 100)
	tracker.Record("storage", "GetObject", 500)
	tracker.Record("database", "PutItem", 1000)
	tracker.Record("serverless", "Invoke", 10000)
	tracker.Record("messagequeue", "SendMessage", 5000)

	// Verify total cost is > 0
	total := tracker.TotalCost()
	if total <= 0 {
		t.Errorf("expected total cost > 0, got %f", total)
	}

	// Verify cost by service
	byService := tracker.CostByService()
	if byService["compute"] <= 0 {
		t.Error("expected compute cost > 0")
	}
	if byService["storage"] <= 0 {
		t.Error("expected storage cost > 0")
	}
	if byService["database"] <= 0 {
		t.Error("expected database cost > 0")
	}

	// Verify cost by operation
	byOp := tracker.CostByOperation()
	if byOp["compute:RunInstances"] <= 0 {
		t.Error("expected RunInstances cost > 0")
	}

	// Verify all costs recorded
	allCosts := tracker.AllCosts()
	if len(allCosts) != 6 {
		t.Errorf("expected 6 cost records, got %d", len(allCosts))
	}
}

func TestCostTrackerCustomRates(t *testing.T) {
	tracker := cost.New()

	// Set custom rate
	tracker.SetRate("compute", "RunInstances", 0.50)

	tracker.Record("compute", "RunInstances", 10)

	total := tracker.TotalCost()
	expected := 5.0 // 0.50 * 10
	if total != expected {
		t.Errorf("expected cost %f, got %f", expected, total)
	}
}

func TestCostTrackerReset(t *testing.T) {
	tracker := cost.New()

	tracker.Record("compute", "RunInstances", 5)
	if tracker.TotalCost() <= 0 {
		t.Error("expected cost > 0 before reset")
	}

	tracker.Reset()
	if tracker.TotalCost() != 0 {
		t.Errorf("expected 0 cost after reset, got %f", tracker.TotalCost())
	}
}

func TestAzureCostQueryFromLibrary(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure(config.WithClock(config.NewFakeClock(time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC))))

	if _, err := p.VirtualMachines.RunInstances(ctx, computedriver.InstanceConfig{
		InstanceType: "Standard_D2s_v3", OSType: "Linux",
	}, 1); err != nil {
		t.Fatalf("RunInstances: %v", err)
	}

	res, err := p.CostManagement.QueryUsage(ctx, "/subscriptions/"+p.SubscriptionID, &costdriver.QueryDefinition{
		Type: "ActualCost", Timeframe: "MonthToDate", DatasetPresent: true,
		Granularity: "Daily", Grouping: []costdriver.Grouping{{Type: "Dimension", Name: "ServiceName"}},
	})
	if err != nil {
		t.Fatalf("QueryUsage: %v", err)
	}

	if len(res.Rows) != 4 || res.Rows[3][1] != "Virtual Machines" || res.Rows[3][2] != 20260304 {
		t.Errorf("rows = %v, want one Virtual Machines row for each day up to 2026-03-04", res.Rows)
	}
}
