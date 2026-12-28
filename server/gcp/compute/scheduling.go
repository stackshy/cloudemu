package compute

import (
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// Scheduling enum values (compute#scheduling).
const (
	maintenanceMigrate   = "MIGRATE"
	maintenanceTerminate = "TERMINATE"
	provisioningStandard = "STANDARD"
	provisioningSpot     = "SPOT"
	terminationStop      = "STOP"
	terminationDelete    = "DELETE"
)

// normalizeScheduling validates a requested scheduling block and fills the
// server-side defaults, matching the compute API: a regular VM defaults to
// automaticRestart=true / onHostMaintenance=MIGRATE, while a preemptible or
// SPOT VM defaults to automaticRestart=false / onHostMaintenance=TERMINATE and
// rejects the opposite explicit values. instanceTerminationAction is only valid
// on SPOT VMs. A nil block yields the regular-VM defaults.
func normalizeScheduling(in *scheduling) (*scheduling, error) {
	s := scheduling{}
	if in != nil {
		s = *in
	}

	if s.NodeAffinities != nil {
		s.NodeAffinities = dropNullElements(s.NodeAffinities)
	}

	if err := validateSchedulingEnums(&s); err != nil {
		return nil, err
	}

	return applySchedulingDefaults(&s)
}

// validateSchedulingEnums defaults provisioningModel to STANDARD and rejects
// out-of-range enum values and an instanceTerminationAction on a non-SPOT VM.
func validateSchedulingEnums(s *scheduling) error {
	if s.ProvisioningModel == "" {
		s.ProvisioningModel = provisioningStandard
	}

	if s.ProvisioningModel != provisioningStandard && s.ProvisioningModel != provisioningSpot {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'resource.scheduling.provisioningModel': '%s'. Must be STANDARD or SPOT.", s.ProvisioningModel)
	}

	if s.OnHostMaintenance != "" && s.OnHostMaintenance != maintenanceMigrate && s.OnHostMaintenance != maintenanceTerminate {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'resource.scheduling.onHostMaintenance': '%s'. Must be MIGRATE or TERMINATE.", s.OnHostMaintenance)
	}

	switch s.InstanceTerminationAction {
	case "", terminationStop, terminationDelete:
	default:
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'resource.scheduling.instanceTerminationAction': '%s'. Must be STOP or DELETE.",
			s.InstanceTerminationAction)
	}

	if s.InstanceTerminationAction != "" && s.ProvisioningModel != provisioningSpot {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'resource.scheduling.instanceTerminationAction': '%s'."+
				" instanceTerminationAction is only supported for SPOT instances.", s.InstanceTerminationAction)
	}

	return nil
}

func applySchedulingDefaults(s *scheduling) (*scheduling, error) {
	if s.Preemptible || s.ProvisioningModel == provisioningSpot {
		if s.AutomaticRestart != nil && *s.AutomaticRestart {
			return nil, cerrors.New(cerrors.InvalidArgument, "Invalid value for field 'resource.scheduling.automaticRestart': 'true'."+
				" Preemptible and Spot instances cannot be automatically restarted.")
		}

		if s.OnHostMaintenance == maintenanceMigrate {
			return nil, cerrors.New(cerrors.InvalidArgument, "Invalid value for field 'resource.scheduling.onHostMaintenance': 'MIGRATE'."+
				" Preemptible and Spot instances can only use TERMINATE.")
		}

		s.AutomaticRestart = boolPtr(false)
		s.OnHostMaintenance = maintenanceTerminate

		return s, nil
	}

	if s.AutomaticRestart == nil {
		s.AutomaticRestart = boolPtr(true)
	}

	if s.OnHostMaintenance == "" {
		s.OnHostMaintenance = maintenanceMigrate
	}

	return s, nil
}

// normalizeShielded merges a requested shieldedInstanceConfig over base (nil
// means the server defaults): omitted fields keep their base value, which for a
// fresh instance is secure boot off, vTPM on and integrity monitoring on.
func normalizeShielded(base, in *shieldedInstanceConfig) *shieldedInstanceConfig {
	out := shieldedInstanceConfig{
		EnableSecureBoot:          boolPtr(false),
		EnableVtpm:                boolPtr(true),
		EnableIntegrityMonitoring: boolPtr(true),
	}

	for _, src := range []*shieldedInstanceConfig{base, in} {
		if src == nil {
			continue
		}

		if src.EnableSecureBoot != nil {
			out.EnableSecureBoot = src.EnableSecureBoot
		}

		if src.EnableVtpm != nil {
			out.EnableVtpm = src.EnableVtpm
		}

		if src.EnableIntegrityMonitoring != nil {
			out.EnableIntegrityMonitoring = src.EnableIntegrityMonitoring
		}
	}

	return &out
}

func boolPtr(b bool) *bool { return &b }

// decodeScheduling returns the instance's stored scheduling block, or the
// regular-VM defaults for an instance created without one (driver-direct).
func decodeScheduling(tags map[string]string) *scheduling {
	if raw := tags[keyScheduling]; raw != "" {
		var s scheduling
		if err := json.Unmarshal([]byte(raw), &s); err == nil {
			return &s
		}
	}

	s, _ := normalizeScheduling(nil)

	return s
}

func decodeShieldedConfig(tags map[string]string) *shieldedInstanceConfig {
	var stored *shieldedInstanceConfig

	if raw := tags[keyShielded]; raw != "" {
		var c shieldedInstanceConfig
		if err := json.Unmarshal([]byte(raw), &c); err == nil {
			stored = &c
		}
	}

	return normalizeShielded(nil, stored)
}

// setScheduling handles POST .../instances/{name}/setScheduling. The body is a
// compute#scheduling that replaces the instance's block. Changing preemptible
// or provisioningModel requires a stopped (TERMINATED) instance.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setScheduling(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var raw json.RawMessage
	if !gcprest.DecodeJSON(w, r, &raw) {
		return
	}

	inst, err := findInZone(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	current := decodeScheduling(inst.Tags)

	merged, err := mergeScheduling(current, raw)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	sched, err := normalizeScheduling(merged)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	// automaticRestart and onHostMaintenance can be changed live, but moving
	// between preemptible/SPOT and STANDARD needs the instance stopped.
	if gcpStatusFor(inst.State) != statusTerminated && changesPreemption(current, sched) {
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, gcprest.ReasonStateNotMet,
			"Instance "+rp.ResourceName+" must be stopped before its preemptibility or provisioning model can be changed."))

		return
	}

	h.applyMutation(w, r, inst.ID, map[string]string{keyScheduling: encodeJSON(sched)}, nil, "")
}

// mergeScheduling overlays a setScheduling body on the current block, so an
// omitted field keeps its value. A change of provisioning model or
// preemptibility drops the current block first, since its restart, maintenance
// and termination settings belong to the old model.
func mergeScheduling(current *scheduling, body json.RawMessage) (*scheduling, error) {
	var requested scheduling
	if err := json.Unmarshal(body, &requested); err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "Invalid scheduling: %v", err)
	}

	merged := *current
	if (requested.ProvisioningModel != "" && requested.ProvisioningModel != current.ProvisioningModel) ||
		(requested.Preemptible && !current.Preemptible) {
		merged = scheduling{}
	}

	if err := json.Unmarshal(body, &merged); err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "Invalid scheduling: %v", err)
	}

	return &merged, nil
}

func changesPreemption(a, b *scheduling) bool {
	return a.Preemptible != b.Preemptible || a.ProvisioningModel != b.ProvisioningModel
}

// updateShieldedInstanceConfig handles POST
// .../instances/{name}/updateShieldedInstanceConfig. Fields present in the body
// overwrite the stored ones; like the real API it needs a stopped instance.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) updateShieldedInstanceConfig(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body shieldedInstanceConfig
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	inst, err := findInZone(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if gcpStatusFor(inst.State) != statusTerminated {
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, gcprest.ReasonStateNotMet,
			"Instance "+rp.ResourceName+" must be stopped before its shielded instance config can be changed."))

		return
	}

	merged := normalizeShielded(decodeShieldedConfig(inst.Tags), &body)

	h.applyMutation(w, r, inst.ID, map[string]string{keyShielded: encodeJSON(merged)}, nil, "")
}
