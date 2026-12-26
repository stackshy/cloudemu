package savingsplans

import (
	"context"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/savingsplans/driver"
)

const (
	// rateUnitHours is the SavingsPlanRateUnit of an hourly compute rate.
	rateUnitHours = "Hrs"
	// sampleRate is the discounted price of an m5.large-class hour. The
	// catalog quotes it for every offering.
	sampleRate         = "0.0464"
	sampleInstanceType = "m5.large"
)

// DescribeSavingsPlansOfferingRates returns the rate of each named offering,
// or of all of them when offeringIDs is empty, in catalog order.
func (s *Mock) DescribeSavingsPlansOfferingRates(_ context.Context, offeringIDs []string) ([]driver.OfferingRate, error) {
	out := make([]driver.OfferingRate, 0, len(s.offerings))

	for i := range s.offerings {
		o := &s.offerings[i]
		if !inList(offeringIDs, o.ID) {
			continue
		}

		rate := driver.Rate{
			Currency: driver.CurrencyUSD, Operation: o.Operation, ProductType: firstProduct(o.ProductTypes), Rate: sampleRate,
			ServiceCode: o.ServiceCode, Unit: rateUnitHours, UsageType: o.UsageType,
		}

		// Only an EC2Instance offering is priced per instance family.
		if o.EC2Family != "" {
			rate.Properties = []driver.Property{{Name: driver.PropInstanceFamily, Value: o.EC2Family}}
		}

		out = append(out, driver.OfferingRate{Offering: copyOffering(o), Rate: rate})
	}

	return out, nil
}

// DescribeSavingsPlanRates returns the rates of one plan.
func (s *Mock) DescribeSavingsPlanRates(_ context.Context, id string) ([]driver.Rate, error) {
	p, ok := s.plans.Get(id)
	if !ok {
		return nil, planNotFound(id)
	}

	return []driver.Rate{{
		Currency: p.Currency, Operation: operationRun, ProductType: firstProduct(p.ProductTypes), Rate: sampleRate,
		ServiceCode: serviceCodeEC2, Unit: rateUnitHours, UsageType: "BoxUsage:" + sampleInstanceType,
		Properties: []driver.Property{
			{Name: driver.PropInstanceType, Value: sampleInstanceType},
			{Name: driver.PropRegion, Value: p.Region},
		},
	}}, nil
}

// firstProduct returns the first product type, or EC2 when there is none.
func firstProduct(products []string) string {
	if len(products) == 0 {
		return productEC2
	}

	return products[0]
}

// inList reports whether v is in list; an empty list takes every value.
func inList(list []string, v string) bool {
	return len(list) == 0 || slices.Contains(list, v)
}
