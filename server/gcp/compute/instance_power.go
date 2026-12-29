package compute

import (
	"context"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// suspendInstance handles POST .../instances/{name}/suspend.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) suspendInstance(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	p, ok := h.compute.(computedriver.GCPInstances)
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
	p, ok := h.compute.(computedriver.GCPInstances)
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
	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if err := op(r.Context(), []string{inst.ID}); err != nil {
		if cerrors.IsFailedPrecondition(err) {
			gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument,
				"Instance '"+rp.ResourceName+"' is in status '"+gcpStatusFor(inst.State)+"', which does not allow "+opType+"."))
			return
		}

		gcprest.WriteCErr(w, err)

		return
	}

	gcprest.WriteComputeOperation(w, r, hostFromRequest(r))
}

// setDiskAutoDelete handles POST .../instances/{name}/setDiskAutoDelete?
// autoDelete={bool}&deviceName={device}. It flips the attached disk's autoDelete
// flag (the disk store and the instance's disks[] stay in step), which
// instances.delete honors.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setDiskAutoDelete(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	q := r.URL.Query()

	autoDelete, err := strconv.ParseBool(q.Get("autoDelete"))
	if err != nil {
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, gcprest.ReasonRequired, "Required field 'autoDelete' not specified"))
		return
	}

	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	diskID, err := h.gce.DiskOfDeviceGCP(r.Context(), inst.ID, q.Get("deviceName"))
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.finishInstanceOp(w, r, h.gce.SetDiskAutoDeleteGCP(r.Context(), diskID, inst.ID, autoDelete))
}
