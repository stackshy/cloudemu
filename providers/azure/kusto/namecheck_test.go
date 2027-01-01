package kusto

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

func TestNameChecks(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())
	ref := driver.ClusterRef{Subscription: "sub", ResourceGroup: "rg", Name: "adxone"}

	if _, _, err := m.CreateOrUpdateCluster(ctx, ref, driver.ClusterInput{Location: "eastus"}); err != nil {
		t.Fatalf("create cluster: %v", err)
	}

	if _, _, err := m.CreateOrUpdateDatabase(ctx, ref, "Logs", driver.DatabaseInput{}); err != nil {
		t.Fatalf("create database: %v", err)
	}

	for _, tc := range []struct{ location, name, reason string }{
		{"eastus", "adxone", "AlreadyExists"},
		{"westus", "adxone", ""},
		{"eastus", "adx", "Invalid"},
		{"eastus", "1cluster", "Invalid"},
		{"eastus", "Upper", "Invalid"},
		{"eastus", "freename", ""},
	} {
		got, err := m.CheckClusterName(ctx, tc.location, tc.name)
		if err != nil || got.Reason != tc.reason || got.Available != (tc.reason == "") {
			t.Errorf("cluster %s in %s: %+v %v", tc.name, tc.location, got, err)
		}
	}

	for name, reason := range map[string]string{"logs": "AlreadyExists", "a/b": "Invalid", "My Data.v2": ""} {
		got, err := m.CheckDatabaseName(ctx, ref, name)
		if err != nil || got.Reason != reason || got.Available != (reason == "") {
			t.Errorf("database %s: %+v %v", name, got, err)
		}
	}

	ref.Name = "missing"
	if _, err := m.CheckDatabaseName(ctx, ref, "x"); !cerrors.IsNotFound(err) {
		t.Errorf("database name of a missing cluster: %v", err)
	}
}
