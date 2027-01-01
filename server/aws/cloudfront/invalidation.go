package cloudfront

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	cfdriver "github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

func (h *Handler) getInvalidation(w http.ResponseWriter, r *http.Request, distID, invID string) {
	inv, err := h.cf.GetInvalidation(r.Context(), distID, invID)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteXML(w, http.StatusOK, toInvalidationXML(inv))
}

func (h *Handler) createInvalidation(w http.ResponseWriter, r *http.Request, distID string) {
	var req invalidationRequest
	if !decodeXML(w, r, &req) {
		return
	}

	if req.Paths.Quantity != len(req.Paths.Items) {
		writeErr(w, cfdriver.ErrInconsistentQuantities)
		return
	}

	inv, err := h.cf.CreateInvalidation(r.Context(), distID, &cfdriver.CreateInvalidationInput{
		CallerReference: req.CallerReference,
		Paths:           req.Paths.Items,
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("Location", distPrefix+"/"+distID+"/"+invalidationSeg+"/"+inv.ID)
	wire.WriteXML(w, http.StatusCreated, toInvalidationXML(inv))
}

func (h *Handler) listInvalidations(w http.ResponseWriter, r *http.Request, distID string) {
	invs, err := h.cf.ListInvalidations(r.Context(), distID)
	if err != nil {
		writeErr(w, err)
		return
	}

	maxItems, marker, ok := pageParams(w, r)
	if !ok {
		return
	}

	page, next, err := pageByKey(invs, marker, maxItems, func(v *cfdriver.Invalidation) string { return v.ID })
	if err != nil {
		writeErr(w, err)
		return
	}

	resp := invalidationListResponse{
		Xmlns:       xmlns,
		Marker:      marker,
		NextMarker:  next,
		MaxItems:    maxItems,
		IsTruncated: next != "",
		Quantity:    len(page),
		Items:       make([]invalidationSummaryXML, 0, len(page)),
	}

	for i := range page {
		resp.Items = append(resp.Items, invalidationSummaryXML{
			ID:         page[i].ID,
			CreateTime: isoTime(page[i].CreateTime),
			Status:     page[i].Status,
		})
	}

	wire.WriteXML(w, http.StatusOK, resp)
}

// toInvalidationXML builds the <Invalidation> response for a stored invalidation.
func toInvalidationXML(inv *cfdriver.Invalidation) invalidationXML {
	return invalidationXML{
		Xmlns:      xmlns,
		ID:         inv.ID,
		Status:     inv.Status,
		CreateTime: isoTime(inv.CreateTime),
		InvalidationBatch: invalidationBatchXML{
			CallerReference: inv.CallerReference,
			Paths: pathsXML{
				Quantity: len(inv.Paths),
				Items:    inv.Paths,
			},
		},
	}
}
