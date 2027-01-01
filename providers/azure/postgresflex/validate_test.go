package postgresflex

import (
	"strings"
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
			_, err := m.CreateInstance(t.Context(), rdsdriver.InstanceConfig{ID: "srv", HighAvailabilityMode: "Bogus"})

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

	if _, err := m.CreateInstance(t.Context(), rdsdriver.InstanceConfig{ID: "srv", Scope: own}); err != nil {
		t.Fatal(err)
	}

	_, err := m.CreateInstance(t.Context(), rdsdriver.InstanceConfig{ID: "srv", Scope: other})
	if !cerrors.IsFailedPrecondition(err) || cerrors.ReasonOf(err) != rdsdriver.ReasonServerNameAlreadyExists {
		t.Errorf("create = %v, want the name in use", err)
	}

	if _, err := m.CreateInstance(t.Context(), rdsdriver.InstanceConfig{ID: "srv", Scope: own}); !cerrors.IsAlreadyExists(err) {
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
		rdsdriver.HAModeDisabled:      {},
		rdsdriver.HAModeZoneRedundant: {MultiAZ: true},
		rdsdriver.HAModeSameZone:      {MultiAZ: true, HighAvailabilityMode: rdsdriver.HAModeSameZone},
	} {
		cfg.ID = strings.ToLower(id)
		if inst, err := m.CreateInstance(t.Context(), cfg); err != nil || inst.HighAvailabilityMode != id {
			t.Errorf("mode = %+v, %v; want %s", inst, err, id)
		}
	}

	off := false

	inst, err := m.ModifyInstance(t.Context(), strings.ToLower(rdsdriver.HAModeZoneRedundant), rdsdriver.ModifyInstanceInput{MultiAZ: &off})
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
