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

// lockedZone resolves the zone and takes applyMu. The returned func releases it.
func (h *Handler) lockedZone(
	w http.ResponseWriter, r *http.Request, rt *route,
) (id string, info *dnsdriver.ZoneInfo, unlock func(), ok bool) {
	zid, err := h.resolveZoneID(r.Context(), rt.project, rt.zone)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return "", nil, nil, false
	}

	h.applyMu.Lock()

	zone, err := h.dns.GetZone(r.Context(), zid)
	if err != nil {
		h.applyMu.Unlock()
		gcprest.WriteCErr(w, err)

		return "", nil, nil, false
	}

	return zid, zone, h.applyMu.Unlock, true
}

// createRRSet serves resourceRecordSets.create. Like every mutation it is a
// single-addition Change, so it shows up in changes.list.
func (h *Handler) createRRSet(w http.ResponseWriter, r *http.Request, rt *route) {
	var rr resourceRecordSetJSON
	if !gcprest.DecodeJSON(w, r, &rr) {
		return
	}

	id, info, unlock, ok := h.lockedZone(w, r, rt)
	if !ok {
		return
	}
	defer unlock()

	if _, ok = h.commitChange(w, r, id, info, &changeJSON{Additions: []resourceRecordSetJSON{rr}}); !ok {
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
			gcprest.WriteError(w, http.StatusNotFound, "notFound",
				"The 'parameters.name' resource named '"+rt.rrName+"' of type '"+rt.rrType+"' does not exist.")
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

func (h *Handler) patchRRSet(w http.ResponseWriter, r *http.Request, rt *route) {
	var req rrsetPatchJSON
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	id, info, unlock, ok := h.lockedZone(w, r, rt)
	if !ok {
		return
	}
	defer unlock()

	rec, ok := h.existingRRSet(w, r, id, rt)
	if !ok {
		return
	}

	old := toRecordSetJSON(rec)
	next := patchedRRSet(&old, &req)

	// A patch that changes nothing returns the record as is, without a change.
	if next.TTL == old.TTL && slices.Equal(next.Rrdatas, old.Rrdatas) && sameRouting(next.RoutingPolicy, old.RoutingPolicy) {
		gcprest.WriteJSON(w, http.StatusOK, old)

		return
	}

	if _, ok = h.commitChange(w, r, id, info, &changeJSON{
		Deletions: []resourceRecordSetJSON{old}, Additions: []resourceRecordSetJSON{next},
	}); !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, next)
}

func (h *Handler) deleteRRSet(w http.ResponseWriter, r *http.Request, rt *route) {
	id, info, unlock, ok := h.lockedZone(w, r, rt)
	if !ok {
		return
	}
	defer unlock()

	rec, ok := h.existingRRSet(w, r, id, rt)
	if !ok {
		return
	}

	if _, ok = h.commitChange(w, r, id, info, &changeJSON{Deletions: []resourceRecordSetJSON{toRecordSetJSON(rec)}}); !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, struct{}{})
}
