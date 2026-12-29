package compute

import (
	"encoding/json"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// withoutNullAffinities drops the null elements that Terraform sends in the
// node affinities, as the API does.
func withoutNullAffinities(s *scheduling) *scheduling {
	if s != nil && s.NodeAffinities != nil {
		s.NodeAffinities = dropNullElements(s.NodeAffinities)
	}

	return s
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

	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.finishInstanceOp(w, r, h.gce.SetSchedulingGCP(r.Context(), inst.ID, dropNullElements(raw)))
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

	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.finishInstanceOp(w, r, h.gce.UpdateShieldedConfigGCP(r.Context(), inst.ID, &body))
}
