package savingsplans

import spprov "github.com/stackshy/cloudemu/v2/providers/aws/savingsplans"

// rateUnitHours is the SavingsPlanRateUnit for a per-hour compute rate.
const rateUnitHours = "Hrs"

// keyRate / keyUnit are rate members shared by the offering and plan rates.
const (
	keyRate = "rate"
	keyUnit = "unit"
)

// sampleRate is the representative discounted Savings Plan rate the seeded
// catalog quotes for an m5.large-class hour.
const sampleRate = "0.0464"

// offeringRateToWire renders a representative SavingsPlanOfferingRate for an
// offering. The rate quotes the offering's discounted hourly price alongside the
// parent offering's terms.
func offeringRateToWire(o *spprov.Offering) map[string]any {
	out := map[string]any{
		keyOperation:   o.Operation,
		keyProductType: firstProduct(o.ProductTypes),
		keyRate:        sampleRate,
		keyServiceCode: o.ServiceCode,
		keyUnit:        rateUnitHours,
		keyUsageType:   o.UsageType,
		"savingsPlanOffering": map[string]any{
			keyOfferingID:      o.ID,
			keyPaymentOption:   o.PaymentOption,
			keyPlanType:        o.PlanType,
			"planDescription":  o.Description,
			keyDurationSeconds: o.DurationSecs,
			keyCurrency:        spprov.CurrencyUSD,
		},
	}

	// instanceFamily only applies to EC2Instance-type offerings; Compute and
	// SageMaker offerings carry no instance family, so the property is omitted
	// rather than emitted with an empty value.
	if o.EC2Family != "" {
		out["properties"] = []map[string]any{
			{propertyName: spprov.PropInstanceFamily, propertyValue: o.EC2Family},
		}
	}

	return out
}

// planRatesFor renders a representative SavingsPlanRate set for a purchased plan.
func planRatesFor(p *spprov.Plan) []map[string]any {
	return []map[string]any{
		{
			keyCurrency:    p.Currency,
			keyOperation:   "RunInstances",
			keyProductType: firstProduct(p.ProductTypes),
			keyRate:        sampleRate,
			keyServiceCode: "AmazonEC2",
			keyUnit:        rateUnitHours,
			keyUsageType:   "BoxUsage:m5.large",
			"properties": []map[string]any{
				{propertyName: "instanceType", propertyValue: "m5.large"},
				{propertyName: spprov.PropRegion, propertyValue: p.Region},
			},
		},
	}
}

// firstProduct returns the first product type, or "EC2" as a stable default when
// the offering lists none.
func firstProduct(products []string) string {
	if len(products) == 0 {
		return "EC2"
	}

	return products[0]
}
