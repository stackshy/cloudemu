package compute

import (
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// setLabels handles POST .../instances/{name}/setLabels: it replaces the
// instance's user labels (internal state tags are preserved).
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setLabels(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body setLabelsRequest
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if !fingerprintMatches(body.LabelFingerprint, labelFingerprintFor(userLabels(inst.Tags))) {
		writeConditionNotMet(w, "labelFingerprint")
		return
	}

	// Remove existing user labels that the new set drops.
	var remove []string

	for k := range userLabels(inst.Tags) {
		if _, keep := body.Labels[k]; !keep {
			remove = append(remove, k)
		}
	}

	h.finishInstanceOp(w, r, h.gce.SetInstanceLabelsGCP(r.Context(), inst.ID, body.Labels, remove))
}

// setMetadata handles POST .../instances/{name}/setMetadata.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setMetadata(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body metadataBlock
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if !fingerprintMatches(body.Fingerprint, metadataResponse(decodeMetadata(inst.Tags)).Fingerprint) {
		writeConditionNotMet(w, "metadata fingerprint")
		return
	}

	h.applyMutation(w, r, inst.ID, map[string]string{keyMetadata: encodeJSON(body.Items)}, nil, "")
}

// setTags handles POST .../instances/{name}/setTags.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setTags(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body tagsBlock
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if !fingerprintMatches(body.Fingerprint, computedriver.GCPFingerprint(strings.Join(inst.NetworkTags, ","))) {
		writeConditionNotMet(w, "tags fingerprint")
		return
	}

	updater, ok := h.compute.(computedriver.GCPInstances)
	if !ok {
		writeNotImplemented(w, "instance setTags")
		return
	}

	h.finishInstanceOp(w, r, updater.UpdateInstanceGCP(r.Context(), inst.ID, &computedriver.GCPInstanceUpdate{NetworkTags: &body.Items}))
}

// setMachineType handles POST .../instances/{name}/setMachineType.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setMachineType(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body setMachineTypeRequest
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.finishInstanceOp(w, r, h.gce.SetMachineTypeGCP(r.Context(), inst.ID, body.MachineType))
}

// attachDisk handles POST .../instances/{name}/attachDisk. It flips the backing
// driver volume to in-use (recording autoDelete) and records the attachment in
// the instance's disks[], so the disk store and the instance view stay in sync.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) attachDisk(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var disk attachedDisk
	if !gcprest.DecodeJSON(w, r, &disk) {
		return
	}

	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	existing := computedriver.GCPDisksOf(inst.Tags)

	attacher, ok := h.compute.(computedriver.GCPDisks)
	if !ok {
		writeNotImplemented(w, "instance attachDisk")
		return
	}

	if err := h.resolveAndAttachDisk(
		r.Context(), inst.ID, rp.ResourceName, len(existing), &disk, rp, hostFromRequest(r), attacher,
	); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	disks := append(existing, disk)

	h.applyMutation(w, r, inst.ID, map[string]string{keyDisks: encodeJSON(disks)}, nil, "")
}

// detachDisk handles POST .../instances/{name}/detachDisk?deviceName=... It flips
// the backing driver volume back to available (clearing its attachment) and
// removes the disk from the instance's disks[].
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) detachDisk(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.finishInstanceOp(w, r, h.gce.DetachDeviceGCP(r.Context(), inst.ID, r.URL.Query().Get("deviceName")))
}

// addAccessConfig handles POST .../instances/{name}/addAccessConfig?
// networkInterface=nic0, appending an external-IP accessConfig to the
// instance's network interface. CloudEmu models a single nic0, so
// networkInterface is accepted (and validated when non-empty) but not used to
// select among multiple NICs. Server-side defaults (type/name/networkTier,
// and a synthesized ephemeral natIP when the caller left it empty) are filled
// the same way instances.insert fills them, so a client that adds an
// accessConfig with no natIP gets one back on the next Get.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) addAccessConfig(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body accessConfig
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	iface := r.URL.Query().Get("networkInterface")
	body.Interface = &iface

	h.finishInstanceOp(w, r, h.gce.AddAccessConfigGCP(r.Context(), inst.ID, &body))
}

// deleteAccessConfig handles POST .../instances/{name}/deleteAccessConfig?
// accessConfig={name}&networkInterface=nic0, removing the named external-IP
// accessConfig from the instance's network interface. Once removed, a natIP
// that named a reserved google_compute_address reads back RESERVED again (the
// address's IN_USE status is derived live from every instance's accessConfigs,
// not stored on the address).
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) deleteAccessConfig(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	query := r.URL.Query()
	iface, name := query.Get("networkInterface"), query.Get("accessConfig")

	if driver, ok := h.gce.(computedriver.GCPAccessConfigDeletion); ok {
		_, err := driver.DeleteInterfaceAccessConfigGCP(r.Context(), rp.ScopeName, rp.ResourceName, iface, name)
		h.finishInstanceOp(w, r, err)

		return
	}

	// Drivers without interface-aware deletion expose separate checks.
	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if err = h.gce.CheckNetworkInterfaceGCP(r.Context(), iface); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.finishInstanceOp(w, r, h.gce.DeleteAccessConfigGCP(r.Context(), inst.ID, name))
}

// setDeletionProtection handles POST .../instances/{name}/
// setDeletionProtection?deletionProtection=true|false, toggling whether
// instances.delete refuses to remove the instance.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setDeletionProtection(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var enabled *bool

	if raw := r.URL.Query().Get("deletionProtection"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			gcprest.WriteCErr(w, cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for field 'deletionProtection': '%s'. Must be true or false.", raw))

			return
		}

		enabled = &v
	}

	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.finishInstanceOp(w, r, h.gce.SetDeletionProtectionGCP(r.Context(), inst.ID, enabled))
}

// applyMutation runs a GCP-specific instance mutation through the mutator
// capability and returns a DONE Operation.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) applyMutation(
	w http.ResponseWriter, r *http.Request, instanceID string, set map[string]string, remove []string, machineType string,
) {
	mutator, ok := h.compute.(computedriver.GCPInstances)
	if !ok {
		writeNotImplemented(w, "instance mutation")
		return
	}

	if err := mutator.MutateInstanceGCP(r.Context(), instanceID, set, remove, machineType); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostFromRequest(r))
}

// fingerprintMatches enforces optimistic-concurrency on the update verbs: an
// incoming fingerprint must equal the resource's current one. An empty incoming
// fingerprint skips the check, matching real GCP's leniency when a client omits
// it.
func fingerprintMatches(incoming, current string) bool {
	return incoming == "" || computedriver.SameGCPFingerprint(incoming, current)
}

// writeConditionNotMet responds with GCP's 412 conditionNotMet, returned when a
// stale fingerprint loses the optimistic-concurrency check on an update verb.
func writeConditionNotMet(w http.ResponseWriter, what string) {
	gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Aborted, gcprest.ReasonConditionNotMet,
		what+" does not match; the resource was modified concurrently"))
}
