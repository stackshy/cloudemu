package savingsplans

import (
	"time"

	"github.com/stackshy/cloudemu/v2/services/savingsplans/driver"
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
	keyDescription     = "description"
	keyProductTypes    = "productTypes"
	keySavingsPlanID   = "savingsPlanId"
	keySearchResults   = "searchResults"
)

// wireFilter is one {"name", "values"} filter element, which
// DescribeSavingsPlans and DescribeSavingsPlansOfferings share.
type wireFilter struct {
	Name   string   `json:"name"`
	Values []string `json:"values"`
}

func toFilters(in []wireFilter) []driver.Filter {
	out := make([]driver.Filter, 0, len(in))
	for _, f := range in {
		out = append(out, driver.Filter(f))
	}

	return out
}

// propertiesToWire renders the properties of an offering or a rate.
func propertiesToWire(props []driver.Property) []map[string]any {
	out := make([]map[string]any, 0, len(props))
	for _, p := range props {
		out = append(out, map[string]any{propertyName: p.Name, propertyValue: p.Value})
	}

	return out
}

// planToWire renders a Savings Plan in the wire (SavingsPlan) JSON shape the
// aws-sdk-go-v2 client deserializes. Times are RFC3339 strings, matching AWS.
func planToWire(p *driver.Plan) map[string]any {
	out := map[string]any{
		keySavingsPlanID:        p.ID,
		"savingsPlanArn":        p.ARN,
		keyOfferingID:           p.OfferingID,
		"commitment":            p.Commitment,
		keyCurrency:             p.Currency,
		"savingsPlanType":       p.PlanType,
		keyPaymentOption:        p.PaymentOption,
		keyProductTypes:         p.ProductTypes,
		"region":                p.Region,
		keyDescription:          p.Description,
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
