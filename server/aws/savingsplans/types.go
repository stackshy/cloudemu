package savingsplans

import (
	"time"

	spprov "github.com/stackshy/cloudemu/v2/providers/aws/savingsplans"
)

// propertyName / propertyValue are the SavingsPlanOfferingProperty member names.
const (
	propertyName  = "name"
	propertyValue = "value"
)

// JSON member names shared by the offering, offering-rate and plan-rate shapes.
const (
	keyOperation       = "operation"
	keyProductType     = "productType"
	keyServiceCode     = "serviceCode"
	keyUsageType       = "usageType"
	keyOfferingID      = "offeringId"
	keyPaymentOption   = "paymentOption"
	keyPlanType        = "planType"
	keyDurationSeconds = "durationSeconds"
	keyCurrency        = "currency"
)

// planToWire renders a Savings Plan in the wire (SavingsPlan) JSON shape the
// aws-sdk-go-v2 client deserializes. Times are RFC3339 strings, matching AWS.
func planToWire(p *spprov.Plan) map[string]any {
	out := map[string]any{
		"savingsPlanId":         p.ID,
		"savingsPlanArn":        p.ARN,
		keyOfferingID:           p.OfferingID,
		"commitment":            p.Commitment,
		keyCurrency:             p.Currency,
		"savingsPlanType":       p.PlanType,
		keyPaymentOption:        p.PaymentOption,
		"productTypes":          p.ProductTypes,
		"region":                p.Region,
		"description":           p.Description,
		"termDurationInSeconds": p.TermSeconds,
		"start":                 p.Start.Format(time.RFC3339),
		"end":                   p.End.Format(time.RFC3339),
		"state":                 p.State,
	}

	if p.EC2Family != "" {
		out["ec2InstanceFamily"] = p.EC2Family
	}

	if p.Upfront != "" {
		out["upfrontPaymentAmount"] = p.Upfront
	}

	if p.Recurring != "" {
		out["recurringPaymentAmount"] = p.Recurring
	}

	if len(p.Tags) > 0 {
		out["tags"] = p.Tags
	}

	return out
}

// offeringToWire renders a catalog offering in the wire (SavingsPlanOffering)
// JSON shape.
func offeringToWire(o *spprov.Offering) map[string]any {
	out := map[string]any{
		keyOfferingID:      o.ID,
		"description":      o.Description,
		keyDurationSeconds: o.DurationSecs,
		keyPaymentOption:   o.PaymentOption,
		keyPlanType:        o.PlanType,
		"productTypes":     o.ProductTypes,
		keyCurrency:        spprov.CurrencyUSD,
		keyServiceCode:     o.ServiceCode,
		keyUsageType:       o.UsageType,
		keyOperation:       o.Operation,
	}

	// properties carries the offering's region / instanceFamily scope (the same
	// keys the offering filters[] match on); region-spanning offerings have none.
	props := o.Properties()
	if len(props) > 0 {
		list := make([]map[string]any, 0, len(props))

		for _, name := range []string{spprov.PropRegion, spprov.PropInstanceFamily} {
			if v, ok := props[name]; ok {
				list = append(list, map[string]any{propertyName: name, propertyValue: v})
			}
		}

		out["properties"] = list
	}

	return out
}
