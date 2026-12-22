package compute

import (
	"context"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// instancePowerer is the GCE-only suspend/resume capability.
type instancePowerer interface {
	SuspendInstancesGCP(ctx context.Context, ids []string) error
	ResumeInstancesGCP(ctx context.Context, ids []string) error
}

// instanceDiskAutoDeleter flips a disk's autoDelete flag in the backing store.
type instanceDiskAutoDeleter interface {
	SetDiskAutoDeleteGCP(volumeID, instanceID string, autoDelete bool) error
}

// suspendInstance handles POST .../instances/{name}/suspend.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) suspendInstance(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	p, ok := h.compute.(instancePowerer)
	if !ok {
		writeNotImplemented(w, "instance suspend")
		return
	}

	h.powerAction(w, r, rp, "suspend", p.SuspendInstancesGCP)
}

// resumeInstance handles POST .../instances/{name}/resume.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) resumeInstance(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	p, ok := h.compute.(instancePowerer)
	if !ok {
		writeNotImplemented(w, "instance resume")
		return
	}

	h.powerAction(w, r, rp, "resume", p.ResumeInstancesGCP)
}

// powerAction runs suspend/resume. Unlike start/stop, an instance in the wrong
// state is a 400 (the verb is not valid for the current status), not a 409.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) powerAction(
	w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, opType string,
	op func(ctx context.Context, ids []string) error,
) {
	inst, err := findInZone(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if err := op(r.Context(), []string{inst.ID}); err != nil {
		if cerrors.IsFailedPrecondition(err) {
			gcprest.WriteError(w, http.StatusBadRequest, "invalid",
				"Instance '"+rp.ResourceName+"' is in status '"+gcpStatusFor(inst.State)+"', which does not allow "+opType+".")
			return
		}

		gcprest.WriteCErr(w, err)

		return
	}

	gcprest.WriteJSON(w, http.StatusOK, h.ops.RecordDone(hostFromRequest(r), rp.Project, rp.Scope, rp.ScopeName,
		"instances", rp.ResourceName, opType))
}

// setDiskAutoDelete handles POST .../instances/{name}/setDiskAutoDelete?
// autoDelete={bool}&deviceName={device}. It flips the attached disk's autoDelete
// flag (the disk store and the instance's disks[] stay in step), which
// instances.delete honors.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setDiskAutoDelete(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	q := r.URL.Query()

	device := q.Get("deviceName")
	if device == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "required", "Required field 'deviceName' not specified")
		return
	}

	autoDelete, err := strconv.ParseBool(q.Get("autoDelete"))
	if err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "required", "Required field 'autoDelete' not specified")
		return
	}

	inst, err := findInZone(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	disks := decodeDisks(inst.Tags)

	idx := -1

	for i := range disks {
		if disks[i].DeviceName == device {
			idx = i
			break
		}
	}

	if idx < 0 {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid",
			"Invalid value for field 'deviceName': '"+device+"'. No disk with this device name is attached to the instance.")

		return
	}

	disks[idx].AutoDelete = autoDelete

	if err := h.setDriverAutoDelete(r.Context(), inst.ID, &disks[idx], rp.ScopeName, autoDelete); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.applyMutation(w, r, rp, inst.ID, "setDiskAutoDelete",
		map[string]string{keyDisks: encodeJSON(disks)}, nil, "")
}

// setDriverAutoDelete mirrors the flag onto the backing driver volume. A
// disks[]-only entry with no backing volume needs no driver update.
func (h *Handler) setDriverAutoDelete(
	ctx context.Context, instanceID string, d *attachedDisk, zone string, autoDelete bool,
) error {
	name := lastSegment(d.Source)
	if name == "" {
		name = d.DeviceName
	}

	vol, err := findDiskByName(ctx, h.compute, name, zone)
	if err != nil {
		return nil //nolint:nilerr // a disks[]-only entry with no backing volume needs no driver update.
	}

	setter, ok := h.compute.(instanceDiskAutoDeleter)
	if !ok {
		return nil
	}

	return setter.SetDiskAutoDeleteGCP(vol.ID, instanceID, autoDelete)
}
