package spanner

import (
	"context"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

func TestCreateValidatesNames(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	good := spdriver.CreateInstanceConfig{Name: instName("orders"), Config: cfgURL, DisplayName: "Orders", NodeCount: 1}

	for name, change := range map[string]func(*spdriver.CreateInstanceConfig){
		"short id":      func(c *spdriver.CreateInstanceConfig) { c.Name = instName("a") },
		"upper id":      func(c *spdriver.CreateInstanceConfig) { c.Name = instName("Orders") },
		"trailing dash": func(c *spdriver.CreateInstanceConfig) { c.Name = instName("orders-") },
		"short display": func(c *spdriver.CreateInstanceConfig) { c.DisplayName = "abc" },
		"long display":  func(c *spdriver.CreateInstanceConfig) { c.DisplayName = strings.Repeat("a", 31) },
		"bare config":   func(c *spdriver.CreateInstanceConfig) { c.Config = "regional-us-central1" },
	} {
		cfg := good
		change(&cfg)

		if _, _, err := m.CreateInstance(ctx, cfg); !cerrors.IsInvalidArgument(err) {
			t.Errorf("%s: got %v, want InvalidArgument", name, err)
		}
	}

	unknown := good
	unknown.Config = "projects/p1/instanceConfigs/regional-mars1"

	if _, _, err := m.CreateInstance(ctx, unknown); !cerrors.IsNotFound(err) {
		t.Errorf("unknown config: got %v, want NotFound", err)
	}

	if _, _, err := m.CreateInstance(ctx, good); err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}

	for _, id := range []string{"d", "1db", "db_", strings.Repeat("a", 31)} {
		_, _, err := m.CreateDatabase(ctx, spdriver.CreateDatabaseConfig{
			Parent: good.Name, Name: good.Name + "/databases/" + id,
		})
		if !cerrors.IsInvalidArgument(err) {
			t.Errorf("database %q: got %v, want InvalidArgument", id, err)
		}
	}
}

func TestAutoscaling(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	auto := spdriver.AutoscalingConfig{
		Limits:  spdriver.AutoscalingLimits{MinProcessingUnits: 2000, MaxProcessingUnits: 4000},
		Targets: spdriver.AutoscalingTargets{HighPriorityCPU: 65, Storage: 90},
	}

	for name, change := range map[string]func(*spdriver.AutoscalingConfig){
		"both units":    func(a *spdriver.AutoscalingConfig) { a.Limits.MinNodes = 2 },
		"no max":        func(a *spdriver.AutoscalingConfig) { a.Limits.MaxProcessingUnits = 0 },
		"max below min": func(a *spdriver.AutoscalingConfig) { a.Limits.MaxProcessingUnits = 1000 },
		"not multiple":  func(a *spdriver.AutoscalingConfig) { a.Limits.MinProcessingUnits = 2500 },
		"cpu high":      func(a *spdriver.AutoscalingConfig) { a.Targets.HighPriorityCPU = 91 },
		"total cpu low": func(a *spdriver.AutoscalingConfig) { a.Targets.TotalCPU = 9 },
		"no storage":    func(a *spdriver.AutoscalingConfig) { a.Targets.Storage = 0 },
		"not read only": func(a *spdriver.AutoscalingConfig) {
			a.Asymmetric = []spdriver.AsymmetricAutoscalingOption{{Location: "us-central1"}}
		},
		"huge max nodes": func(a *spdriver.AutoscalingConfig) { a.Limits.MaxNodes, a.Limits.MaxProcessingUnits = 1<<62, 0 },
	} {
		cfg := auto
		change(&cfg)

		_, _, err := m.CreateInstance(ctx, spdriver.CreateInstanceConfig{
			Name: instName("bad"), Config: cfgURL, DisplayName: "Bad one", Autoscaling: &cfg,
		})
		if !cerrors.IsInvalidArgument(err) {
			t.Errorf("%s: got %v, want InvalidArgument", name, err)
		}
	}

	inst, _, err := m.CreateInstance(ctx, spdriver.CreateInstanceConfig{
		Name: instName("auto"), Config: cfgURL, DisplayName: "Auto", NodeCount: 9, Autoscaling: &auto,
	})
	if err != nil || inst.NodeCount != 2 || inst.ProcessingUnits != 2000 {
		t.Fatalf("create: %v %+v", err, inst)
	}

	next := auto
	next.Limits = spdriver.AutoscalingLimits{MinNodes: 3, MaxNodes: 5}

	inst, _, err = m.UpdateInstance(ctx, inst.Name, spdriver.UpdateInstanceConfig{
		Autoscaling: &next,
		FieldMask: []string{
			"autoscalingconfig.autoscalinglimits.minnodes", "autoscalingconfig.autoscalinglimits.maxnodes",
			"autoscalingconfig.autoscalinglimits.minprocessingunits", "autoscalingconfig.autoscalinglimits.maxprocessingunits",
		},
	})
	if err != nil || inst.ProcessingUnits != 3000 || inst.Autoscaling.Limits != next.Limits {
		t.Fatalf("masked update: %v %+v", err, inst)
	}

	inst, _, err = m.UpdateInstance(ctx, inst.Name, spdriver.UpdateInstanceConfig{
		ProcessingUnits: 1000, FieldMask: []string{"autoscalingconfig", "processingunits"},
	})
	if err != nil || inst.Autoscaling != nil || inst.ProcessingUnits != 1000 {
		t.Fatalf("disable: %v %+v", err, inst)
	}
}

func TestRefuseMissingID(t *testing.T) {
	m := New(config.NewOptions(), operations.New(config.RealClock{}, operations.Limits{}))

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "instance", Message: "instanceId is required", Call: func() error {
			_, _, err := m.CreateInstance(t.Context(), spdriver.CreateInstanceConfig{Name: "projects/p/instances/"})

			return err
		}},
		{Name: "database", Message: "createStatement must be of the form CREATE DATABASE `name`", Call: func() error {
			_, _, err := m.CreateDatabase(t.Context(), spdriver.CreateDatabaseConfig{
				Parent: "projects/p/instances/i", Name: "projects/p/instances/i/databases/",
			})

			return err
		}},
		{Name: "restored database", Message: "databaseId is required", Call: func() error {
			_, _, err := m.RestoreDatabase(t.Context(), "projects/p/instances/i/databases/", "b")

			return err
		}},
	})
}
