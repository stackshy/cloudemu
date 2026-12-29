package clouddns

import (
	"net/http"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
)

// rrsetPatchJSON is a resourceRecordSets.patch body; pointers distinguish an
// omitted field from an explicit zero.
type rrsetPatchJSON struct {
	TTL           *int64                   `json:"ttl"`
	Rrdatas       []string                 `json:"rrdatas"`
	RoutingPolicy *dnsdriver.RoutingPolicy `json:"routingPolicy"`
}

// createRRSet serves resourceRecordSets.create. Like every mutation it is a
// single-addition Change, so it shows up in changes.list.
func (h *Handler) createRRSet(w http.ResponseWriter, r *http.Request, rt *route) {
	var rr resourceRecordSetJSON
	if !gcprest.DecodeJSON(w, r, &rr) {
		return
	}

	id, err := h.resolveZoneID(r.Context(), rt.project, rt.zone)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	req := &changeJSON{Additions: []resourceRecordSetJSON{rr}}
	if !h.checkRecordSets(w, id, req) {
		return
	}

	if _, err := h.commitChange(r, id, req); err != nil {
		writeChangeErr(w, err)
		return
	}

	rr.Kind = kindResourceRecordSet
	gcprest.WriteJSON(w, http.StatusOK, rr)
}

func (h *Handler) serveRRSet(w http.ResponseWriter, r *http.Request, rt *route) {
	switch r.Method {
	case http.MethodGet:
		h.getRRSet(w, r, rt)
	case http.MethodPatch:
		h.patchRRSet(w, r, rt)
	case http.MethodDelete:
		h.deleteRRSet(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

func (h *Handler) existingRRSet(w http.ResponseWriter, r *http.Request, id string, rt *route) (*dnsdriver.RecordInfo, bool) {
	rec, err := h.dns.GetRecord(r.Context(), id, rt.rrName, rt.rrType)
	if err != nil {
		if cerrors.IsNotFound(err) {
			gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound,
				"The 'parameters.name' resource named '"+rt.rrName+"' of type '"+rt.rrType+"' does not exist."))
		} else {
			gcprest.WriteCErr(w, err)
		}

		return nil, false
	}

	return rec, true
}

func (h *Handler) getRRSet(w http.ResponseWriter, r *http.Request, rt *route) {
	id, err := h.resolveZoneID(r.Context(), rt.project, rt.zone)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if rec, ok := h.existingRRSet(w, r, id, rt); ok {
		gcprest.WriteJSON(w, http.StatusOK, toRecordSetJSON(rec))
	}
}

// patchedRRSet overlays a patch onto a record set. Static rrdatas and a routing
// policy replace each other.
func patchedRRSet(old *resourceRecordSetJSON, req *rrsetPatchJSON) resourceRecordSetJSON {
	next := *old

	if req.TTL != nil {
		next.TTL = *req.TTL
	}

	if len(req.Rrdatas) > 0 {
		next.Rrdatas, next.RoutingPolicy = req.Rrdatas, nil
	}

	if req.RoutingPolicy != nil {
		req.RoutingPolicy.DropEmptyTargets()
		next.RoutingPolicy, next.Rrdatas = req.RoutingPolicy, nil
	}

	return next
}

// rrsetAttempts bounds how often a patch or delete reads the record set
// again after a concurrent change moved it first.
const rrsetAttempts = 8

// changeRRSet commits the change build makes from the record set as it
// stands. A patch or delete names the record set by name and type only, so
// when a concurrent change moves it between the read and the commit (the
// deletion no longer matches) it reads it again, like Cloud DNS applying the
// request to the current record set. build returns nil when there is nothing
// to change. On failure it has written the error.
func (h *Handler) changeRRSet(
	w http.ResponseWriter, r *http.Request, rt *route, build func(rec *dnsdriver.RecordInfo) *changeJSON,
) (*changeJSON, bool) {
	id, err := h.resolveZoneID(r.Context(), rt.project, rt.zone)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return nil, false
	}

	for attempt := 1; ; attempt++ {
		rec, ok := h.existingRRSet(w, r, id, rt)
		if !ok {
			return nil, false
		}

		req := build(rec)
		if req == nil {
			return nil, true
		}

		if !h.checkRecordSets(w, id, req) {
			return nil, false
		}

		_, err := h.commitChange(r, id, req)
		if err == nil {
			return req, true
		}

		if attempt == rrsetAttempts || cerrors.ReasonOf(err) != dnsdriver.ReasonDeletionMismatch {
			writeChangeErr(w, err)
			return nil, false
		}
	}
}

func (h *Handler) patchRRSet(w http.ResponseWriter, r *http.Request, rt *route) {
	var req rrsetPatchJSON
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	var unchanged resourceRecordSetJSON

	change, ok := h.changeRRSet(w, r, rt, func(rec *dnsdriver.RecordInfo) *changeJSON {
		old := toRecordSetJSON(rec)
		next := patchedRRSet(&old, &req)

		// A patch that changes nothing returns the record as is, without a change.
		if next.TTL == old.TTL && slices.Equal(next.Rrdatas, old.Rrdatas) && sameRouting(next.RoutingPolicy, old.RoutingPolicy) {
			unchanged = old
			return nil
		}

		return &changeJSON{Deletions: []resourceRecordSetJSON{old}, Additions: []resourceRecordSetJSON{next}}
	})

	switch {
	case !ok:
	case change == nil:
		gcprest.WriteJSON(w, http.StatusOK, unchanged)
	default:
		gcprest.WriteJSON(w, http.StatusOK, change.Additions[0])
	}
}

func (h *Handler) deleteRRSet(w http.ResponseWriter, r *http.Request, rt *route) {
	_, ok := h.changeRRSet(w, r, rt, func(rec *dnsdriver.RecordInfo) *changeJSON {
		return &changeJSON{Deletions: []resourceRecordSetJSON{toRecordSetJSON(rec)}}
	})
	if ok {
		gcprest.WriteJSON(w, http.StatusOK, struct{}{})
	}
}
