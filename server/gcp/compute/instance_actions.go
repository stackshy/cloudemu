package compute

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	gcecompute "github.com/stackshy/cloudemu/v2/providers/gcp/compute"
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

	inst, err := findInZone(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if err := gcecompute.ValidateLabels(fieldSetLabels, body.Labels); err != nil {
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

	h.applyMutation(w, r, rp, inst.ID, "setLabels", body.Labels, remove, "")
}

// setMetadata handles POST .../instances/{name}/setMetadata.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setMetadata(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body metadataBlock
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	inst, err := findInZone(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if !fingerprintMatches(body.Fingerprint, metadataResponse(decodeMetadata(inst.Tags)).Fingerprint) {
		writeConditionNotMet(w, "metadata fingerprint")
		return
	}

	h.applyMutation(w, r, rp, inst.ID, "setMetadata",
		map[string]string{keyMetadata: encodeJSON(body.Items)}, nil, "")
}

// setTags handles POST .../instances/{name}/setTags.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setTags(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body tagsBlock
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	inst, err := findInZone(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if !fingerprintMatches(body.Fingerprint, fingerprint(strings.Join(decodeNetTags(inst.Tags), ","))) {
		writeConditionNotMet(w, "tags fingerprint")
		return
	}

	h.applyMutation(w, r, rp, inst.ID, "setTags",
		map[string]string{keyNetTags: encodeJSON(body.Items)}, nil, "")
}

// setMachineType handles POST .../instances/{name}/setMachineType.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setMachineType(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body setMachineTypeRequest
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	inst, err := findInZone(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	// Real GCP rejects changing the machine type of an instance that is not
	// TERMINATED (stopped) with a 400. The VM must be stopped first.
	if gcpStatusFor(inst.State) != statusTerminated {
		gcprest.WriteError(w, http.StatusBadRequest, "conditionNotMet",
			"Instance "+rp.ResourceName+" must be stopped before the machine type can be changed.")

		return
	}

	if err := checkMachineType(body.MachineType, rp.Project, rp.ScopeName); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.applyMutation(w, r, rp, inst.ID, "setMachineType", nil, nil, machineTypeShort(body.MachineType))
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

	inst, err := findInZone(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	existing := decodeDisks(inst.Tags)

	attacher, ok := h.compute.(instanceDiskAttacher)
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

	h.applyMutation(w, r, rp, inst.ID, "attachDisk",
		map[string]string{keyDisks: encodeJSON(disks)}, nil, "")
}

// detachDisk handles POST .../instances/{name}/detachDisk?deviceName=... It flips
// the backing driver volume back to available (clearing its attachment) and
// removes the disk from the instance's disks[].
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) detachDisk(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	device := r.URL.Query().Get("deviceName")
	if device == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "deviceName is required")
		return
	}

	inst, err := findInZone(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	current := decodeDisks(inst.Tags)
	kept := make([]attachedDisk, 0, len(current))

	var detached *attachedDisk

	for i := range current {
		if current[i].DeviceName == device {
			detached = &current[i]
			continue
		}

		kept = append(kept, current[i])
	}

	if detached == nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "no attached disk with deviceName "+device)
		return
	}

	if err := h.detachDriverVolume(r.Context(), inst.ID, detached, rp.ScopeName); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.applyMutation(w, r, rp, inst.ID, "detachDisk",
		map[string]string{keyDisks: encodeJSON(kept)}, nil, "")
}

// detachDriverVolume flips the driver volume backing a detached disks[] entry
// back to available. The disk is resolved by its recorded source (or, lacking
// one, its device name); a volume that cannot be resolved is a no-op so a
// disks[]-only entry never blocks the detach.
func (h *Handler) detachDriverVolume(
	ctx context.Context, instanceID string, d *attachedDisk, zone string,
) error {
	name := lastSegment(d.Source)
	if name == "" {
		name = d.DeviceName
	}

	vol, err := findDiskByName(ctx, h.compute, name, zone)
	if err != nil {
		return nil //nolint:nilerr // a disks[]-only entry with no backing volume needs no driver detach.
	}

	return h.compute.DetachVolume(ctx, vol.ID, instanceID, d.DeviceName)
}

// addAccessConfig handles POST .../instances/{name}/addAccessConfig?
// networkInterface=nic0, giving the instance's network interface its external-IP
// accessConfig. CloudEmu models a single nic0, so any other networkInterface is
// refused, as is a second accessConfig on the interface. Server-side defaults
// (type/name/networkTier, and a synthesized ephemeral natIP when the caller left
// it empty) are filled the same way instances.insert fills them, so a client
// that adds an accessConfig with no natIP gets one back on the next Get.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) addAccessConfig(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body accessConfig
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	inst, ok := h.nicTarget(w, r, rp)
	if !ok {
		return
	}

	updater, ok := h.compute.(instanceUpdater)
	if !ok {
		writeNotImplemented(w, "instance addAccessConfig")
		return
	}

	added := []accessConfig{fillAccessConfigDefaults(&body, rp.ResourceName, 0)}

	err := updater.UpdateInstanceGCP(inst.ID, &gcecompute.InstanceUpdateGCP{
		Set:          map[string]string{keyAccessConfigs: encodeJSON(added)},
		Precondition: func(now *computedriver.Instance) bool { return len(decodeAccessConfigs(now.Tags)) == 0 },
	})
	if errors.Is(err, gcecompute.ErrStaleInstance) {
		err = tooManyAccessConfigs("networkInterface", nicName)
	}

	h.finishInstanceOp(w, r, rp, inst.ID, "addAccessConfig", err)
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
	name := r.URL.Query().Get("accessConfig")
	if name == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "accessConfig is required")
		return
	}

	inst, ok := h.nicTarget(w, r, rp)
	if !ok {
		return
	}

	current := decodeAccessConfigs(inst.Tags)
	kept := make([]accessConfig, 0, len(current))

	found := false

	for i := range current {
		if current[i].Name == name {
			found = true
			continue
		}

		kept = append(kept, current[i])
	}

	if !found {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "no accessConfig named "+name)
		return
	}

	h.applyMutation(w, r, rp, inst.ID, "deleteAccessConfig",
		map[string]string{keyAccessConfigs: encodeJSON(kept)}, nil, "")
}

// setDeletionProtection handles POST .../instances/{name}/
// setDeletionProtection?deletionProtection=true|false, toggling whether
// instances.delete refuses to remove the instance. The parameter defaults to
// true.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setDeletionProtection(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	enabled := true

	if raw := r.URL.Query().Get("deletionProtection"); raw != "" {
		var err error
		if enabled, err = strconv.ParseBool(raw); err != nil {
			gcprest.WriteCErr(w, invalidField("deletionProtection", raw, "Must be true or false."))
			return
		}
	}

	inst, err := findInZone(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	set := map[string]string{}

	var remove []string

	if enabled {
		set[keyDeletionProtection] = tagValueTrue
	} else {
		remove = append(remove, keyDeletionProtection)
	}

	h.applyMutation(w, r, rp, inst.ID, "setDeletionProtection", set, remove, "")
}

// applyMutation runs a GCP-specific instance mutation through the mutator
// capability and returns a DONE Operation.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) applyMutation(
	w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath,
	instanceID, opType string, set map[string]string, remove []string, machineType string,
) {
	mutator, ok := h.compute.(instanceMutator)
	if !ok {
		writeNotImplemented(w, "instance mutation: "+opType)
		return
	}

	if err := mutator.MutateInstanceGCP(instanceID, set, remove, machineType); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, h.instanceOp(r, rp, instanceID, opType))
}

// fingerprintMatches enforces optimistic-concurrency on the update verbs: an
// incoming fingerprint must equal the resource's current one. An empty incoming
// fingerprint skips the check, matching real GCP's leniency when a client omits
// it.
func fingerprintMatches(incoming, current string) bool {
	return incoming == "" || gcecompute.SameFingerprint(incoming, current)
}

// writeConditionNotMet responds with GCP's 412 conditionNotMet, returned when a
// stale fingerprint loses the optimistic-concurrency check on an update verb.
func writeConditionNotMet(w http.ResponseWriter, what string) {
	gcprest.WriteError(w, http.StatusPreconditionFailed, "conditionNotMet",
		what+" does not match; the resource was modified concurrently")
}
