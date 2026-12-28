package snapshots

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

const (
	// accessLevelRead is the default SAS access level when none is given.
	accessLevelRead = "Read"

	// defaultAccessDuration is the SAS lifetime (seconds) applied when the
	// request omits durationInSeconds (Azure's own default is 3600).
	defaultAccessDuration = 3600
)

// actionDepth is the path depth of {name}/{action} after the resource type.
const actionDepth = 2

// isAccessAction reports whether rp addresses beginGetAccess/endGetAccess on a
// named snapshot.
func isAccessAction(rp *azurearm.ResourcePath) bool {
	return rp.Depth == actionDepth &&
		(strings.EqualFold(rp.SubResource, "beginGetAccess") || strings.EqualFold(rp.SubResource, "endGetAccess"))
}

// serveAction dispatches the POST SAS actions on a named snapshot:
// beginGetAccess (grant a time-bounded SAS URI) and endGetAccess (revoke it).
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveAction(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed,
			"method not allowed: "+r.Method+" "+r.URL.Path))

		return
	}

	switch strings.ToLower(rp.SubResource) {
	case "begingetaccess":
		h.beginGetAccess(w, r, rp)
	case "endgetaccess":
		h.endGetAccess(w, r, rp)
	default:
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "not implemented: action "+rp.SubResource))
	}
}

// controller returns the driver's snapshot controller, or writes a 501.
func (h *Handler) controller(w http.ResponseWriter) (computedriver.AzureSnapshotController, bool) {
	ctrl, ok := h.compute.(computedriver.AzureSnapshotController)
	if !ok {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "snapshot operations not supported"))
	}

	return ctrl, ok
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) beginGetAccess(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	ctrl, ok := h.controller(w)
	if !ok {
		return
	}

	snap, err := findSnapshotByName(r.Context(), h.compute, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	var req grantAccessData

	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	access := req.Access
	if access == "" {
		access = accessLevelRead
	}

	duration := req.DurationInSeconds
	if duration <= 0 {
		duration = defaultAccessDuration
	}

	sas, err := ctrl.GrantSnapshotAccess(r.Context(), snap.ID, access, duration)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, accessURIResponse{AccessSAS: sas})
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) endGetAccess(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	ctrl, ok := h.controller(w)
	if !ok {
		return
	}

	snap, err := findSnapshotByName(r.Context(), h.compute, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if err := ctrl.RevokeSnapshotAccess(r.Context(), snap.ID); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// update handles PATCH snapshots/{name} (SnapshotUpdate): tags are replaced
// wholesale and diskSizeGB may grow. The cloudemu-internal bookkeeping tags are
// carried over so the snapshot stays addressable.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) update(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	ctrl, ok := h.controller(w)
	if !ok {
		return
	}

	var req snapshotRequest

	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	snap, err := findSnapshotByName(r.Context(), h.compute, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	var tags map[string]string

	if req.Tags != nil {
		tags = mergeSnapshotTags(
			req.Tags, rp.ResourceName, rp.ResourceGroup, tagOr(snap.Tags, subTag, rp.Subscription),
			tagOr(snap.Tags, createOptionTag, ""), tagOr(snap.Tags, sourceIDTag, ""),
		)
	}

	updated, err := ctrl.UpdateSnapshot(r.Context(), snap.ID, tags, req.Properties.DiskSizeGB)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toSnapshotResponse(updated, rp, ""))
}
