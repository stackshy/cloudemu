package compute

import (
	"context"
	"encoding/json"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// Values of instanceTerminationAction.
const (
	terminationStop   = "STOP"
	terminationDelete = "DELETE"
)

func badScheduling(field, value, why string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for field 'resource.scheduling.%s': '%s'. %s", field, value, why)
}

// NormalizeSchedulingGCP checks a scheduling block and fills its defaults. A
// regular instance restarts and migrates; a preemptible or Spot one does
// neither and refuses to be told so.
func (*Mock) NormalizeSchedulingGCP(_ context.Context, in *driver.GCPScheduling) (*driver.GCPScheduling, error) {
	return normalizeScheduling(in)
}

func normalizeScheduling(in *driver.GCPScheduling) (*driver.GCPScheduling, error) {
	s := driver.GCPScheduling{}
	if in != nil {
		s = *in
	}

	if s.ProvisioningModel == "" {
		s.ProvisioningModel = driver.GCPProvisioningStandard
	}

	if err := checkSchedulingValues(&s); err != nil {
		return nil, err
	}

	if err := fillScheduling(&s, s.Preemptible || s.ProvisioningModel == driver.GCPProvisioningSpot); err != nil {
		return nil, err
	}

	return &s, nil
}

// fillScheduling fills the restart and maintenance settings, which an
// interruptible instance has no choice in.
func fillScheduling(s *driver.GCPScheduling, interruptible bool) error {
	switch {
	case interruptible && s.AutomaticRestart != nil && *s.AutomaticRestart:
		return badScheduling("automaticRestart", "true", "Preemptible and Spot instances cannot be automatically restarted.")
	case interruptible && s.OnHostMaintenance == driver.GCPMaintenanceMigrate:
		return badScheduling("onHostMaintenance", "MIGRATE", "Preemptible and Spot instances can only use TERMINATE.")
	}

	if s.AutomaticRestart == nil {
		restart := !interruptible
		s.AutomaticRestart = &restart
	}

	if s.OnHostMaintenance == "" {
		s.OnHostMaintenance = driver.GCPMaintenanceMigrate
		if interruptible {
			s.OnHostMaintenance = driver.GCPMaintenanceTerminate
		}
	}

	return nil
}

func checkSchedulingValues(s *driver.GCPScheduling) error {
	if s.ProvisioningModel != driver.GCPProvisioningStandard && s.ProvisioningModel != driver.GCPProvisioningSpot {
		return badScheduling("provisioningModel", s.ProvisioningModel, "Must be STANDARD or SPOT.")
	}

	switch s.OnHostMaintenance {
	case "", driver.GCPMaintenanceMigrate, driver.GCPMaintenanceTerminate:
	default:
		return badScheduling("onHostMaintenance", s.OnHostMaintenance, "Must be MIGRATE or TERMINATE.")
	}

	switch s.InstanceTerminationAction {
	case "":
		return nil
	case terminationStop, terminationDelete:
	default:
		return badScheduling("instanceTerminationAction", s.InstanceTerminationAction, "Must be STOP or DELETE.")
	}

	if s.ProvisioningModel != driver.GCPProvisioningSpot {
		return badScheduling("instanceTerminationAction", s.InstanceTerminationAction,
			"instanceTerminationAction is only supported for SPOT instances.")
	}

	return nil
}

// SetSchedulingGCP lays change over the scheduling block of an instance.
// Restart and maintenance settings change live; a move between preemptible or
// Spot and standard needs a stopped instance.
//
//cloudemu:operation compute
func (m *Mock) SetSchedulingGCP(_ context.Context, instanceID string, change json.RawMessage) error {
	return m.editInstance(instanceID, func(inst *instanceData) error {
		current := driver.GCPSchedulingOf(inst.Tags)

		merged, err := mergeScheduling(current, change)
		if err != nil {
			return err
		}

		sched, err := normalizeScheduling(merged)
		if err != nil {
			return err
		}

		if sched.Preemptible != current.Preemptible || sched.ProvisioningModel != current.ProvisioningModel {
			if err := mustBeStopped(inst, "its preemptibility or provisioning model"); err != nil {
				return err
			}
		}

		inst.setTag(driver.GCPSchedulingTag, encodeTag(sched))

		return nil
	})
}

// mergeScheduling lays change over current, so a field left out keeps its
// value. A change of provisioning model or preemptibility starts from an empty
// block: the restart, maintenance and termination settings belong to the old one.
func mergeScheduling(current *driver.GCPScheduling, change json.RawMessage) (*driver.GCPScheduling, error) {
	var requested driver.GCPScheduling
	if err := json.Unmarshal(change, &requested); err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "Invalid scheduling: %v", err)
	}

	if (requested.ProvisioningModel != "" && requested.ProvisioningModel != current.ProvisioningModel) ||
		(requested.Preemptible && !current.Preemptible) {
		return &requested, nil
	}

	merged := *current
	if err := json.Unmarshal(change, &merged); err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "Invalid scheduling: %v", err)
	}

	return &merged, nil
}
