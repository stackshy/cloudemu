package cloudsql

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func TestCreateInstanceValidatesFields(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	bad := []rdsdriver.InstanceConfig{
		{ID: "a", Engine: "FOO"},
		{ID: "Upper", Engine: "POSTGRES_15"},
		{ID: "1starts-digit", Engine: "POSTGRES_15"},
		{ID: "ends-", Engine: "POSTGRES_15"},
		{ID: "a", Engine: "POSTGRES_15", InstanceClass: "huge"},
	}

	for _, cfg := range bad {
		if _, err := m.CreateInstance(ctx, cfg); !cerrors.IsInvalidArgument(err) {
			t.Errorf("CreateInstance(%+v) err = %v, want InvalidArgument", cfg, err)
		}
	}

	for i, cfg := range []rdsdriver.InstanceConfig{
		{Engine: "MYSQL_8_0_36", InstanceClass: "db-perf-optimized-N-2"},
		{Engine: "POSTGRES_18", InstanceClass: "db-f1-micro"},
		{Engine: "SQLSERVER_2022_WEB", InstanceClass: "db-custom-4-26624"},
		{Engine: "MYSQL_8_4", InstanceClass: "db-n1-highmem-8"},
	} {
		cfg.ID = "perm-" + string(rune('a'+i))
		if _, err := m.CreateInstance(ctx, cfg); err != nil {
			t.Errorf("CreateInstance(%+v) = %v, want ok", cfg, err)
		}
	}

	if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "ok-1", Engine: "MYSQL_8_0", InstanceClass: "db-custom-2-7680"}); err != nil {
		t.Fatalf("valid create: %v", err)
	}
}

func TestModifyInstanceBumpsSettingsVersionAndValidates(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	inst, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "v", Engine: "POSTGRES_15"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if inst.GCPSettingsVersion != 1 {
		t.Fatalf("initial settingsVersion = %d, want 1", inst.GCPSettingsVersion)
	}

	out, err := m.ModifyInstance(ctx, "v", rdsdriver.ModifyInstanceInput{InstanceClass: "db-custom-4-15360"})
	if err != nil || out.GCPSettingsVersion != 2 {
		t.Fatalf("modify: version=%v err=%v, want 2", out, err)
	}

	if _, err := m.ModifyInstance(ctx, "v", rdsdriver.ModifyInstanceInput{InstanceClass: "huge"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("bad tier err = %v, want InvalidArgument", err)
	}

	if _, err := m.ModifyInstance(ctx, "v", rdsdriver.ModifyInstanceInput{EngineVersion: "FOO"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("bad version err = %v, want InvalidArgument", err)
	}
}
