package savingsplans

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/services/savingsplans/driver"
)

// keyRate / keyUnit are rate members shared by the offering and plan rates.
const (
	keyRate = "rate"
	keyUnit = "unit"
)

func (h *Handler) describeOfferingRates(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SavingsPlanOfferingIDs []string `json:"savingsPlanOfferingIds"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	rates, err := h.sp.DescribeSavingsPlansOfferingRates(r.Context(), req.SavingsPlanOfferingIDs)
	if err != nil {
		writeErr(w, err)

		return
	}

	out := make([]map[string]any, 0, len(rates))
	for i := range rates {
		out = append(out, offeringRateToWire(&rates[i]))
	}

	wire.WriteJSON(w, map[string]any{keySearchResults: out})
}

func (h *Handler) describePlanRates(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SavingsPlanID string `json:"savingsPlanId"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	rates, err := h.sp.DescribeSavingsPlanRates(r.Context(), req.SavingsPlanID)
	if err != nil {
		writeErr(w, err)

		return
	}

	out := make([]map[string]any, 0, len(rates))

	for i := range rates {
		rate := rateToWire(&rates[i])
		rate[keyCurrency] = rates[i].Currency
		out = append(out, rate)
	}

	wire.WriteJSON(w, map[string]any{keySavingsPlanID: req.SavingsPlanID, keySearchResults: out})
}

// rateToWire renders the members SavingsPlanRate and SavingsPlanOfferingRate
// share. A rate with no properties omits them.
func rateToWire(r *driver.Rate) map[string]any {
	out := map[string]any{
		keyOperation:   r.Operation,
		keyProductType: r.ProductType,
		keyRate:        r.Rate,
		keyServiceCode: r.ServiceCode,
		keyUnit:        r.Unit,
		keyUsageType:   r.UsageType,
	}

	if len(r.Properties) > 0 {
		out["properties"] = propertiesToWire(r.Properties)
	}

	return out
}

// offeringRateToWire renders a SavingsPlanOfferingRate: the rate with the
// terms of the offering it belongs to.
func offeringRateToWire(r *driver.OfferingRate) map[string]any {
	o := &r.Offering
	out := rateToWire(&r.Rate)

	out["savingsPlanOffering"] = map[string]any{
		keyOfferingID:      o.ID,
		keyPaymentOption:   o.PaymentOption,
		keyPlanType:        o.PlanType,
		"planDescription":  o.Description,
		keyDurationSeconds: o.DurationSecs,
		keyCurrency:        r.Rate.Currency,
	}

	return out
}
