package serverkit

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/pricing"
)

// costLine is one always-on resource with its estimated monthly cost.
type costLine struct {
	Provider   string  `json:"provider"`
	Service    string  `json:"service"`
	Type       string  `json:"type"`
	ID         string  `json:"id"`
	MonthlyUSD float64 `json:"monthlyUsd"`
}

// serveCost answers GET /_cloudemu/cost with an estimated monthly cost of the
// current inventory (always-on resources only; usage-based services excluded).
// A backend's Inventory holds one or more discovery engines: AWS contributes
// one per live region, so the estimate adds up every region under "aws".
func serveCost(w http.ResponseWriter, r *http.Request, backends []*Backend) {
	var (
		lines     []costLine
		total     float64
		byService = map[string]float64{}
	)

	for _, b := range backends {
		if b.Inventory == nil {
			continue
		}

		for _, eng := range b.Inventory() {
			res, err := eng.ListAll(r.Context())
			if err != nil {
				writeNetErr(w, http.StatusInternalServerError, err.Error())

				return
			}

			for i := range res {
				rr := &res[i]

				est := pricing.Monthly(rr.Provider, rr.Service, rr.Type, rr.SKU, rr.Region, rr.Properties)
				if est <= 0 || !pricing.ComputeInstanceBillable(rr.Service, rr.Type, rr.State) {
					continue
				}

				lines = append(lines, costLine{Provider: b.Name, Service: rr.Service, Type: rr.Type, ID: rr.ID, MonthlyUSD: est})
				total += est
				byService[b.Name+"/"+rr.Service] += est
			}
		}
	}

	writeNetJSON(w, map[string]any{
		"estimatedMonthlyUsd": total,
		"byService":           byService,
		"resources":           lines,
	})
}
