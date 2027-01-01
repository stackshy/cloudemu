package appinsights

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/insightscomponents/driver"
)

// subBillingFeatures is the components/{c}/currentbillingfeatures child.
const subBillingFeatures = "currentbillingfeatures"

// billingRequest is the writable shape of a currentbillingfeatures PUT.
type billingRequest struct {
	CurrentBillingFeatures []string       `json:"CurrentBillingFeatures"`
	DataVolumeCap          map[string]any `json:"DataVolumeCap"`
}

// serveBillingFeatures answers components/{c}/currentbillingfeatures, an
// always-present singleton of an existing component.
func (h *Handler) serveBillingFeatures(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch r.Method {
	case http.MethodGet:
		h.getBillingFeatures(w, r, rp)
	case http.MethodPut:
		h.putBillingFeatures(w, r, rp)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func (h *Handler) getBillingFeatures(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	features, err := h.components.GetBillingFeatures(r.Context(), refOf(rp))
	if err != nil {
		writeComponentErr(w, rp, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, features)
}

func (h *Handler) putBillingFeatures(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var req billingRequest
	if !azurearm.DecodeJSONFor(w, r, &req, func() bool { return h.exists(w, r, rp, writeComponentErr) }) {
		return
	}

	features, err := h.components.UpdateBillingFeatures(r.Context(), refOf(rp), &driver.BillingFeaturesInput{
		CurrentBillingFeatures: req.CurrentBillingFeatures, DataVolumeCap: req.DataVolumeCap,
	})
	if err != nil {
		writeComponentErr(w, rp, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, features)
}
