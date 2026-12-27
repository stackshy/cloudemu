package cloudsql

import (
	"context"
	"errors"
	"strings"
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

func TestCreateInstanceAcceptsFamilyNames(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	cases := []struct {
		engine, wantVersion string
		wantPort            int
	}{
		{"postgres", "POSTGRES_16", defaultPortPostgres},
		{"PostgreSQL", "POSTGRES_16", defaultPortPostgres},
		{"mysql", "MYSQL_8_0", defaultPortMySQL},
		{"sqlserver", "SQLSERVER_2019_STANDARD", defaultPortSQLServer},
		{"POSTGRES_17", "POSTGRES_17", defaultPortPostgres},
		{"SQLSERVER_2022_WEB", "SQLSERVER_2022_WEB", defaultPortSQLServer},
	}

	for i, tc := range cases {
		inst, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "fam-" + string(rune('a'+i)), Engine: tc.engine})
		if err != nil {
			t.Fatalf("CreateInstance(%q): %v", tc.engine, err)
		}

		if inst.Engine != tc.wantVersion || inst.Port != tc.wantPort {
			t.Errorf("CreateInstance(%q) = %s port %d, want %s port %d", tc.engine, inst.Engine, inst.Port, tc.wantVersion, tc.wantPort)
		}
	}

	if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "fam-x", Engine: "SQLSERVER_2019"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("SQLSERVER_2019 err = %v, want InvalidArgument (no edition)", err)
	}
}

func TestInstanceNameLengthCountsProject(t *testing.T) {
	m := newTestMock() // project "mock-project"
	ctx := context.Background()

	room := maxQualifiedNameLen - len("mock-project:")
	fits := "a" + strings.Repeat("b", room-1)

	if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: fits, Engine: "POSTGRES_15"}); err != nil {
		t.Fatalf("name of %d chars: %v", len(fits), err)
	}

	if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: fits + "c", Engine: "POSTGRES_15"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("name of %d chars err = %v, want InvalidArgument", len(fits)+1, err)
	}
}

func TestModifyInstanceRejectsBeforeSideEffects(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "p1", Engine: "POSTGRES_15", MasterUserPassword: "old"}); err != nil {
		t.Fatalf("create: %v", err)
	}

	bad := []rdsdriver.ModifyInstanceInput{
		{InstanceClass: "huge", MasterUserPassword: "new", GCPActivationPolicy: activationNever},
		{EngineVersion: "FOO", MasterUserPassword: "new", GCPActivationPolicy: activationNever},
		{GCPSettingsVersion: 5, MasterUserPassword: "new", GCPActivationPolicy: activationNever},
	}

	for _, in := range bad {
		if _, err := m.ModifyInstance(ctx, "p1", in); err == nil {
			t.Fatalf("ModifyInstance(%+v) succeeded, want error", in)
		}
	}

	got, _ := m.DescribeInstances(ctx, []string{"p1"})
	if got[0].State != rdsdriver.StateAvailable || got[0].GCPSettingsVersion != 1 || m.rootPasswords["mock-project/p1"] != "old" {
		t.Fatalf("after rejected updates state=%s version=%d password=%q, want unchanged",
			got[0].State, got[0].GCPSettingsVersion, m.rootPasswords["mock-project/p1"])
	}

	_, err := m.ModifyInstance(ctx, "p1", rdsdriver.ModifyInstanceInput{GCPSettingsVersion: 3})
	if !errors.Is(err, rdsdriver.ErrSettingsVersionMismatch) || !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("stale version err = %v, want ErrSettingsVersionMismatch + FailedPrecondition", err)
	}

	out, err := m.ModifyInstance(ctx, "p1", rdsdriver.ModifyInstanceInput{GCPSettingsVersion: 1, GCPActivationPolicy: activationNever})
	if err != nil || out.State != rdsdriver.StateStopped || out.GCPSettingsVersion != 2 {
		t.Fatalf("stop via policy = %+v err=%v, want stopped version 2", out, err)
	}

	out, err = m.ModifyInstance(ctx, "p1", rdsdriver.ModifyInstanceInput{GCPActivationPolicy: activationAlways})
	if err != nil || out.State != rdsdriver.StateAvailable {
		t.Fatalf("start via policy = %+v err=%v, want available", out, err)
	}
}

func TestModifyInstanceStopGuardKeepsSettings(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "pri", Engine: "POSTGRES_15"}); err != nil {
		t.Fatalf("create primary: %v", err)
	}

	if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "rep", Engine: "POSTGRES_15", MasterInstanceName: "pri"}); err != nil {
		t.Fatalf("create replica: %v", err)
	}

	_, err := m.ModifyInstance(ctx, "pri", rdsdriver.ModifyInstanceInput{InstanceClass: "db-g1-small", GCPActivationPolicy: activationNever})
	if !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("stop primary with replica err = %v, want FailedPrecondition", err)
	}

	got, _ := m.DescribeInstances(ctx, []string{"pri"})
	if got[0].InstanceClass == "db-g1-small" || got[0].GCPSettingsVersion != 1 {
		t.Fatalf("rejected stop applied the tier: %+v", got[0])
	}
}

func TestCloneInstanceValidatesNameAndResetsVersion(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "src", Engine: "POSTGRES_15"}); err != nil {
		t.Fatalf("create: %v", err)
	}

	for range 4 {
		if _, err := m.ModifyInstance(ctx, "src", rdsdriver.ModifyInstanceInput{InstanceClass: "db-f1-micro"}); err != nil {
			t.Fatalf("modify: %v", err)
		}
	}

	if _, err := m.CloneInstance(ctx, "src", "Bad_Clone"); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("clone to Bad_Clone err = %v, want InvalidArgument", err)
	}

	clone, err := m.CloneInstance(ctx, "src", "good-clone")
	if err != nil || clone.GCPSettingsVersion != 1 {
		t.Fatalf("clone = %+v err=%v, want settingsVersion 1", clone, err)
	}
}
