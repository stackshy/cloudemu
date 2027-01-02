package postgresflex

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestUnknownHAModeIsRefused(t *testing.T) {
	m := newTestMock()
	row := func(name string, call func() error) drivertest.Refusal {
		return drivertest.Refusal{
			Name: name, Call: call, Reason: "InvalidParameterValue", Message: "invalid highAvailability.mode: Bogus",
		}
	}

	drivertest.RunRefusals(t, []drivertest.Refusal{
		row("create", func() error {
			_, err := m.CreateInstance(t.Context(), rdsdriver.InstanceConfig{ID: "srv", MasterUsername: "pgadm", HighAvailabilityMode: "Bogus"})

			return err
		}),
		row("update", func() error {
			_, err := m.ModifyInstance(t.Context(), "ghost", rdsdriver.ModifyInstanceInput{HighAvailabilityMode: "Bogus"})

			return err
		}),
		row("restore", func() error {
			_, err := m.RestoreInstanceFromSnapshot(t.Context(), rdsdriver.RestoreInstanceInput{
				NewInstanceID: "srv", SnapshotID: "ghost", HighAvailabilityMode: "Bogus",
			})

			return err
		}),
	})
}

func TestServerOfAnotherResourceGroup(t *testing.T) {
	m := newTestMock()
	own, other := scope.Scope{ResourceGroup: "rg"}, scope.Scope{ResourceGroup: "rg2"}

	if _, err := m.CreateInstance(t.Context(), rdsdriver.InstanceConfig{ID: "srv", MasterUsername: "pgadm", Scope: own}); err != nil {
		t.Fatal(err)
	}

	_, err := m.CreateInstance(t.Context(), rdsdriver.InstanceConfig{ID: "srv", MasterUsername: "pgadm", Scope: other})
	if !cerrors.IsFailedPrecondition(err) || cerrors.ReasonOf(err) != rdsdriver.ReasonServerNameInUse {
		t.Errorf("create = %v, want the name in use", err)
	}

	if _, err := m.CreateInstance(t.Context(), rdsdriver.InstanceConfig{ID: "srv", MasterUsername: "pgadm", Scope: own}); !cerrors.IsAlreadyExists(err) {
		t.Errorf("create again = %v, want AlreadyExists", err)
	}

	if _, err := m.GetInstanceInScope(t.Context(), "srv", other); !cerrors.IsNotFound(err) {
		t.Errorf("get = %v, want NotFound", err)
	}

	change := rdsdriver.ModifyInstanceInput{EngineVersion: "9"}
	if _, err := m.ModifyInstanceInScope(t.Context(), "srv", change, other); !cerrors.IsNotFound(err) {
		t.Errorf("modify = %v, want NotFound", err)
	}

	if inst, err := m.GetInstanceInScope(t.Context(), "srv", own); err != nil || inst.EngineVersion == "9" {
		t.Errorf("server = %+v, %v; want it unchanged", inst, err)
	}
}

func TestDefaultHAMode(t *testing.T) {
	m := newTestMock()

	for id, cfg := range map[string]rdsdriver.InstanceConfig{
		rdsdriver.HAModeDisabled:      {MasterUsername: "pgadm"},
		rdsdriver.HAModeZoneRedundant: {MasterUsername: "pgadm", SKUTier: "GeneralPurpose", MultiAZ: true},
		rdsdriver.HAModeSameZone:      {MasterUsername: "pgadm", SKUTier: "GeneralPurpose", MultiAZ: true, HighAvailabilityMode: rdsdriver.HAModeSameZone},
	} {
		cfg.ID = id
		if inst, err := m.CreateInstance(t.Context(), cfg); err != nil || inst.HighAvailabilityMode != id {
			t.Errorf("mode = %+v, %v; want %s", inst, err, id)
		}
	}

	off := false

	inst, err := m.ModifyInstance(t.Context(), rdsdriver.HAModeZoneRedundant, rdsdriver.ModifyInstanceInput{MultiAZ: &off})
	if err != nil || inst.HighAvailabilityMode != rdsdriver.HAModeDisabled {
		t.Errorf("mode without a second zone = %+v, %v; want Disabled", inst, err)
	}
}

// TestRestoreFillsHAMode restores a state saved before servers had a default mode.
func TestRestoreFillsHAMode(t *testing.T) {
	src, dst := newTestMock(), newTestMock()
	src.instances.Set("old", rdsdriver.Instance{ID: "old"})

	data, err := snapshottest.Take(t.Context(), src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	if err := dst.Restore(t.Context(), data); err != nil {
		t.Fatal(err)
	}

	if inst, ok := dst.instances.Get("old"); !ok || inst.HighAvailabilityMode != rdsdriver.HAModeDisabled {
		t.Errorf("restored mode = %q, want Disabled", inst.HighAvailabilityMode)
	}
}

func TestCreateInstanceRefusesInvalidValues(t *testing.T) {
	base := rdsdriver.InstanceConfig{
		ID:                    "srv",
		EngineVersion:         "16",
		SKUTier:               "GeneralPurpose",
		AllocatedStorage:      64,
		BackupRetentionPeriod: 7,
		MasterUsername:        "pgadm",
	}

	tests := []struct {
		name    string
		change  func(*rdsdriver.InstanceConfig)
		message string
	}{
		{"unknown version", func(c *rdsdriver.InstanceConfig) { c.EngineVersion = "99" }, "invalid version: 99"},
		{"unknown tier", func(c *rdsdriver.InstanceConfig) { c.SKUTier = "Nope" }, "invalid sku.tier: Nope"},
		{"storage below 32 GiB", func(c *rdsdriver.InstanceConfig) { c.AllocatedStorage = 7 },
			"invalid storage.storageSizeGB: 7 (must be between 32 and 65536)"},
		{"storage above 64 TiB", func(c *rdsdriver.InstanceConfig) { c.AllocatedStorage = 65537 },
			"invalid storage.storageSizeGB: 65537 (must be between 32 and 65536)"},
		{"backup retention above 35 days", func(c *rdsdriver.InstanceConfig) { c.BackupRetentionPeriod = 500 },
			"invalid backup.backupRetentionDays: 500 (must be between 7 and 35)"},
		{"backup retention below 7 days", func(c *rdsdriver.InstanceConfig) { c.BackupRetentionPeriod = 6 },
			"invalid backup.backupRetentionDays: 6 (must be between 7 and 35)"},
		{"missing administrator", func(c *rdsdriver.InstanceConfig) { c.MasterUsername = "" },
			"administratorLogin is required"},
		{"missing administrator with password auth enabled", func(c *rdsdriver.InstanceConfig) {
			c.MasterUsername = ""
			c.PasswordAuth = "Enabled"
		}, "administratorLogin is required"},
		{"zone redundant HA on Burstable", func(c *rdsdriver.InstanceConfig) {
			c.SKUTier = "Burstable"
			c.HighAvailabilityMode = rdsdriver.HAModeZoneRedundant
		}, "ZoneRedundant high availability is not supported on the Burstable tier"},
		{"zone redundant HA on default Burstable", func(c *rdsdriver.InstanceConfig) {
			c.SKUTier = ""
			c.HighAvailabilityMode = rdsdriver.HAModeZoneRedundant
		}, "ZoneRedundant high availability is not supported on the Burstable tier"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			cfg := base
			tc.change(&cfg)

			_, err := m.CreateInstance(t.Context(), cfg)
			if !cerrors.IsInvalidArgument(err) || cerrors.ReasonOf(err) != "InvalidParameterValue" ||
				cerrors.Message(err) != tc.message {
				t.Fatalf("err = %v (reason %q), want InvalidArgument InvalidParameterValue %q",
					err, cerrors.ReasonOf(err), tc.message)
			}

			if _, ok := m.instances.Get(cfg.ID); ok {
				t.Fatalf("refused create stored server %q", cfg.ID)
			}
		})
	}
}

func TestCreateInstanceAcceptsValidValues(t *testing.T) {
	base := rdsdriver.InstanceConfig{
		EngineVersion:         "16",
		SKUTier:               "GeneralPurpose",
		AllocatedStorage:      32,
		BackupRetentionPeriod: 35,
		MasterUsername:        "pgadm",
	}

	for _, version := range []string{"11", "12", "13", "14", "15", "16", "17", "18", "19"} {
		t.Run("version "+version, func(t *testing.T) {
			m := newTestMock()
			cfg := base
			cfg.ID = "version-" + version
			cfg.EngineVersion = version

			if _, err := m.CreateInstance(t.Context(), cfg); err != nil {
				t.Fatalf("version %s: %v", version, err)
			}
		})
	}

	t.Run("maximum storage", func(t *testing.T) {
		m := newTestMock()
		cfg := base
		cfg.ID = "max-storage"
		cfg.AllocatedStorage = 65536

		if _, err := m.CreateInstance(t.Context(), cfg); err != nil {
			t.Fatalf("maximum storage create: %v", err)
		}
	})

	t.Run("replica without administrator", func(t *testing.T) {
		m := newTestMock()
		cfg := base
		cfg.ID = "replica"
		cfg.MasterInstanceName = "primary"
		cfg.MasterUsername = ""

		if _, err := m.CreateInstance(t.Context(), cfg); err != nil {
			t.Fatalf("replica create: %v", err)
		}
	})

	t.Run("entra only without administrator", func(t *testing.T) {
		m := newTestMock()
		cfg := base
		cfg.ID = "entra-only"
		cfg.MasterUsername = ""
		cfg.PasswordAuth = "Disabled"

		inst, err := m.CreateInstance(t.Context(), cfg)
		if err != nil {
			t.Fatalf("entra-only create: %v", err)
		}

		if inst.PasswordAuth != "Disabled" {
			t.Fatalf("password auth = %q, want Disabled", inst.PasswordAuth)
		}
	})

	t.Run("restore without administrator", func(t *testing.T) {
		m := newTestMock()
		cfg := base
		cfg.ID = "src"
		if _, err := m.CreateInstance(t.Context(), cfg); err != nil {
			t.Fatalf("source create: %v", err)
		}

		if _, err := m.CreateSnapshot(t.Context(), rdsdriver.SnapshotConfig{ID: "snap", InstanceID: "src"}); err != nil {
			t.Fatalf("snapshot: %v", err)
		}

		if _, err := m.RestoreInstanceFromSnapshot(t.Context(), rdsdriver.RestoreInstanceInput{
			NewInstanceID: "restored", SnapshotID: "snap",
		}); err != nil {
			t.Fatalf("restore without administrator: %v", err)
		}
	})
}

func TestModifyInstanceRefusesInvalidChanges(t *testing.T) {
	base := rdsdriver.InstanceConfig{
		ID:                    "srv",
		EngineVersion:         "16",
		SKUTier:               "GeneralPurpose",
		AllocatedStorage:      64,
		BackupRetentionPeriod: 7,
		MasterUsername:        "pgadm",
	}

	tests := []struct {
		name    string
		input   rdsdriver.ModifyInstanceInput
		message string
	}{
		{"major version downgrade", rdsdriver.ModifyInstanceInput{EngineVersion: "11"},
			"engine version cannot be downgraded from 16 to 11"},
		{"unknown version", rdsdriver.ModifyInstanceInput{EngineVersion: "99"}, "invalid version: 99"},
		{"smaller storage", rdsdriver.ModifyInstanceInput{AllocatedStorage: 32},
			"storage size cannot be decreased from 64 to 32 GiB"},
		{"tiny storage", rdsdriver.ModifyInstanceInput{AllocatedStorage: 1},
			"storage size cannot be decreased from 64 to 1 GiB"},
		{"unknown tier", rdsdriver.ModifyInstanceInput{SKUTier: "Nope"}, "invalid sku.tier: Nope"},
		{"backup retention above 35 days", rdsdriver.ModifyInstanceInput{BackupRetentionPeriod: 500},
			"invalid backup.backupRetentionDays: 500 (must be between 7 and 35)"},
		{"zone redundant HA on Burstable", rdsdriver.ModifyInstanceInput{
			SKUTier: "Burstable", HighAvailabilityMode: rdsdriver.HAModeZoneRedundant,
		}, "ZoneRedundant high availability is not supported on the Burstable tier"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			if _, err := m.CreateInstance(t.Context(), base); err != nil {
				t.Fatalf("seed create: %v", err)
			}

			_, err := m.ModifyInstance(t.Context(), base.ID, tc.input)
			if !cerrors.IsInvalidArgument(err) || cerrors.ReasonOf(err) != "InvalidParameterValue" ||
				cerrors.Message(err) != tc.message {
				t.Fatalf("err = %v (reason %q), want InvalidArgument InvalidParameterValue %q",
					err, cerrors.ReasonOf(err), tc.message)
			}

			inst, ok := m.instances.Get(base.ID)
			if !ok {
				t.Fatal("refused update removed the server")
			}

			if inst.EngineVersion != base.EngineVersion || inst.AllocatedStorage != base.AllocatedStorage ||
				inst.SKUTier != base.SKUTier || inst.BackupRetentionPeriod != base.BackupRetentionPeriod {
				t.Fatalf("refused update changed server: %+v", inst)
			}
		})
	}
}

func TestModifyInstanceAcceptsUpgradeAndGrowth(t *testing.T) {
	m := newTestMock()
	base := rdsdriver.InstanceConfig{
		ID: "srv", EngineVersion: "16", SKUTier: "GeneralPurpose",
		AllocatedStorage: 64, BackupRetentionPeriod: 7, MasterUsername: "pgadm",
	}

	if _, err := m.CreateInstance(t.Context(), base); err != nil {
		t.Fatalf("seed create: %v", err)
	}

	inst, err := m.ModifyInstance(t.Context(), base.ID, rdsdriver.ModifyInstanceInput{
		EngineVersion: "17", AllocatedStorage: 128, BackupRetentionPeriod: 35,
		SKUTier: "MemoryOptimized", HighAvailabilityMode: rdsdriver.HAModeZoneRedundant,
	})
	if err != nil {
		t.Fatalf("valid update: %v", err)
	}

	if inst.EngineVersion != "17" || inst.AllocatedStorage != 128 ||
		inst.BackupRetentionPeriod != 35 || inst.SKUTier != "MemoryOptimized" ||
		inst.HighAvailabilityMode != rdsdriver.HAModeZoneRedundant {
		t.Fatalf("updated server = %+v", inst)
	}
}

func TestModifyInstanceUpdatesPasswordAuth(t *testing.T) {
	m := newTestMock()
	base := rdsdriver.InstanceConfig{
		ID: "srv", MasterUsername: "pgadm", SKUTier: "GeneralPurpose",
	}

	if _, err := m.CreateInstance(t.Context(), base); err != nil {
		t.Fatalf("seed create: %v", err)
	}

	inst, err := m.ModifyInstance(t.Context(), base.ID, rdsdriver.ModifyInstanceInput{PasswordAuth: "Disabled"})
	if err != nil {
		t.Fatalf("password auth update: %v", err)
	}

	if inst.PasswordAuth != "Disabled" {
		t.Fatalf("password auth = %q, want Disabled", inst.PasswordAuth)
	}
}

// TestModifyInstanceTagsOnlyOnSavedStateServer covers a server restored from
// saved state whose stored HA mode is ZoneRedundant on the default Burstable
// tier: a tags-only PATCH must pass even though the stored pair is invalid.
func TestModifyInstanceTagsOnlyOnSavedStateServer(t *testing.T) {
	for _, tc := range []struct {
		name string
		tier string
	}{
		{"explicit Burstable", "Burstable"},
		{"default tier", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			m.instances.Set("old", rdsdriver.Instance{
				ID:                    "old",
				EngineVersion:         "16",
				SKUTier:               tc.tier,
				AllocatedStorage:      32,
				BackupRetentionPeriod: 7,
				HighAvailabilityMode:  rdsdriver.HAModeZoneRedundant,
				MultiAZ:               true,
				State:                 rdsdriver.StateAvailable,
			})

			inst, err := m.ModifyInstance(t.Context(), "old", rdsdriver.ModifyInstanceInput{
				Tags: map[string]string{"env": "prod"},
			})
			if err != nil {
				t.Fatalf("tags-only update: %v", err)
			}

			if inst.Tags["env"] != "prod" {
				t.Fatalf("tags = %+v, want env=prod", inst.Tags)
			}
		})
	}
}

func TestModifyInstanceChecksHAWhenHAModeChanges(t *testing.T) {
	m := newTestMock()
	base := rdsdriver.InstanceConfig{
		ID: "srv", MasterUsername: "pgadm", SKUTier: "Burstable",
	}

	if _, err := m.CreateInstance(t.Context(), base); err != nil {
		t.Fatalf("seed create: %v", err)
	}

	_, err := m.ModifyInstance(t.Context(), base.ID, rdsdriver.ModifyInstanceInput{
		HighAvailabilityMode: rdsdriver.HAModeZoneRedundant,
	})
	if !cerrors.IsInvalidArgument(err) || cerrors.ReasonOf(err) != "InvalidParameterValue" ||
		cerrors.Message(err) != "ZoneRedundant high availability is not supported on the Burstable tier" {
		t.Fatalf("err = %v (reason %q), want InvalidArgument InvalidParameterValue", err, cerrors.ReasonOf(err))
	}
}
