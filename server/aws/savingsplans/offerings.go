package savingsplans

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/services/savingsplans/driver"
)

func (h *Handler) describeOfferings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OfferingIDs    []string     `json:"offeringIds"`
		PaymentOptions []string     `json:"paymentOptions"`
		ProductType    string       `json:"productType"`
		PlanTypes      []string     `json:"planTypes"`
		Durations      []int64      `json:"durations"`
		Currencies     []string     `json:"currencies"`
		Descriptions   []string     `json:"descriptions"`
		ServiceCodes   []string     `json:"serviceCodes"`
		UsageTypes     []string     `json:"usageTypes"`
		Operations     []string     `json:"operations"`
		Filters        []wireFilter `json:"filters"`
		MaxResults     int          `json:"maxResults"`
		NextToken      string       `json:"nextToken"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	matched, err := h.sp.DescribeSavingsPlansOfferings(r.Context(), &driver.OfferingFilter{
		IDs:            req.OfferingIDs,
		PlanTypes:      req.PlanTypes,
		PaymentOptions: req.PaymentOptions,
		Durations:      req.Durations,
		Currencies:     req.Currencies,
		Descriptions:   req.Descriptions,
		ServiceCodes:   req.ServiceCodes,
		UsageTypes:     req.UsageTypes,
		Operations:     req.Operations,
		ProductType:    req.ProductType,
		Attrs:          toFilters(req.Filters),
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	// DescribeSavingsPlansOfferings documents maxResults 0-1000 (0 = all).
	offerings, next, err := paginate(matched, func(o *driver.Offering) string { return o.ID }, pageRequest{
		maxResults: req.MaxResults, set: true, nextToken: req.NextToken,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	out := make([]map[string]any, 0, len(offerings))
	for i := range offerings {
		out = append(out, offeringToWire(&offerings[i]))
	}

	writePage(w, keySearchResults, out, next)
}

// offeringToWire renders a catalog offering in the wire (SavingsPlanOffering)
// JSON shape.
func offeringToWire(o *driver.Offering) map[string]any {
	out := map[string]any{
		keyOfferingID:      o.ID,
		keyDescription:     o.Description,
		keyDurationSeconds: o.DurationSecs,
		keyPaymentOption:   o.PaymentOption,
		keyPlanType:        o.PlanType,
		keyProductTypes:    o.ProductTypes,
		keyCurrency:        driver.CurrencyUSD,
		keyServiceCode:     o.ServiceCode,
		keyUsageType:       o.UsageType,
		keyOperation:       o.Operation,
	}

	// properties carries the region and instance family the offering filters[]
	// match on; an offering that covers every region has none.
	if props := o.Properties(); len(props) > 0 {
		out["properties"] = propertiesToWire(props)
	}

	return out
}
