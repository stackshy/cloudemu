package loadbalancer

// Target pool verbs: addInstance, removeInstance, addHealthCheck,
// removeHealthCheck, setBackup and getHealth.

import (
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

type targetPoolRequest struct {
	Instances    []instanceRef `json:"instances,omitempty"`
	Instance     string        `json:"instance,omitempty"`
	Target       string        `json:"target,omitempty"`
	HealthChecks []struct {
		HealthCheck string `json:"healthCheck,omitempty"`
	} `json:"healthChecks,omitempty"`
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) targetPoolAction(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) bool {
	if r.Method != http.MethodPost {
		return false
	}

	switch rp.Action {
	case actionAddInstance, "removeInstance", actionAddHealthCheck, actionRemoveHealthCheck, actionSetBackup, actionGetHealth:
	default:
		return false
	}

	var req targetPoolRequest
	if !gcprest.DecodeJSON(w, r, &req) {
		return true
	}

	switch rp.Action {
	case actionGetHealth:
		h.targetPoolHealth(w, r, rp, req.Instance)
	case actionSetBackup:
		h.setTargetPoolBackup(w, r, rp, req.Target)
	default:
		h.editTargetPoolList(w, r, rp, &req)
	}

	return true
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) editTargetPoolList(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, req *targetPoolRequest) {
	field, add := fieldInstances, rp.Action == actionAddInstance || rp.Action == actionAddHealthCheck

	refs := make([]string, 0, len(req.Instances))

	for i := range req.Instances {
		refs = append(refs, req.Instances[i].Instance)
	}

	if rp.Action == actionAddHealthCheck || rp.Action == actionRemoveHealthCheck {
		field, refs = fieldHealthChecks, make([]string, 0, len(req.HealthChecks))
		for i := range req.HealthChecks {
			refs = append(refs, req.HealthChecks[i].HealthCheck)
		}
	}

	if add && field == fieldHealthChecks {
		if err := h.validateGCPResourceRefs(r.Context(), rp, map[string]any{field: toAnySlice(refs)}); err != nil {
			gcprest.WriteCErr(w, err)
			return
		}
	}

	h.editGCPResource(w, r, rp, rp.Action, func(res *lbdriver.GCPResource) {
		res.Body[field] = toAnySlice(applyMembership(stringList(res.Body[field]), refs, add))
	})
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setTargetPoolBackup(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, target string) {
	ratio, err := strconv.ParseFloat(r.URL.Query().Get("failoverRatio"), 64)
	hasRatio := err == nil

	if target != "" {
		if err := h.requireGCPResource(r.Context(), rp, resourceTargetPools, target, "target"); err != nil {
			gcprest.WriteCErr(w, err)
			return
		}

		if !hasRatio || ratio < 0 || ratio > 1 {
			gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "Invalid value for field 'failoverRatio'."))
			return
		}
	}

	h.editGCPResource(w, r, rp, rp.Action, func(res *lbdriver.GCPResource) {
		if target == "" {
			delete(res.Body, "backupPool")
			delete(res.Body, "failoverRatio")

			return
		}

		res.Body["backupPool"], res.Body["failoverRatio"] = target, ratio
	})
}

// targetPoolHealth reports an instance of the pool as HEALTHY.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) targetPoolHealth(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, instance string) {
	store, ok := h.gcpStore()
	if !ok {
		gcprest.WriteError(w, http.StatusNotImplemented, "notImplemented", "load balancer driver has no GCP resource store")
		return
	}

	res, err := store.GetGCPResource(r.Context(), rp.ResourceType, scopeKeyOf(rp), rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	health := []healthStatus{}

	for _, member := range stringList(res.Body[fieldInstances]) {
		if instance == "" || lastPathSegment(member) == lastPathSegment(instance) {
			health = append(health, healthStatus{HealthState: healthStateHealthy, Instance: member})
		}
	}

	gcprest.WriteJSON(w, http.StatusOK, map[string]any{fieldKind: "compute#targetPoolInstanceHealth", "healthStatus": health})
}

// stringList reads a stored list of references.
func stringList(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))

		for _, e := range t {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}

		return out
	}

	return nil
}
