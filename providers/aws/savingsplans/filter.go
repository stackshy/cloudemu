package savingsplans

import (
	"slices"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/savingsplans/driver"
)

// Filter names DescribeSavingsPlans understands (SavingsPlansFilterName). Others
// are tolerated and ignored, matching the permissive real API.
const (
	filterRegion        = "region"
	filterEC2Family     = "ec2-instance-family"
	filterInstanceFam   = "instance-family"
	filterCommitment    = "commitment"
	filterUpfront       = "upfront"
	filterTerm          = "term"
	filterSavingsType   = "savings-plan-type"
	filterPaymentOption = "payment-option"
)

// planMatches reports whether plan p satisfies the filter. state is the plan's
// clock-derived effective state, so the States dimension filters on the live
// lifecycle, not the value frozen at creation.
func planMatches(f *driver.PlanFilter, p *driver.Plan, state string) bool {
	if !inList(f.IDs, p.ID) || !inList(f.ARNs, p.ARN) || !inList(f.States, state) {
		return false
	}

	for _, attr := range f.Attrs {
		if !planAttrMatches(p, attr) {
			return false
		}
	}

	return true
}

// planAttrMatches reports whether plan p satisfies one attribute filter. An
// unknown filter name is tolerated (matches).
func planAttrMatches(p *driver.Plan, attr driver.Filter) bool {
	var got string

	switch attr.Name {
	case filterRegion:
		got = p.Region
	case filterEC2Family, filterInstanceFam:
		got = p.EC2Family
	case filterCommitment:
		got = p.Commitment
	case filterUpfront:
		got = p.Upfront
	case filterTerm:
		got = strconv.FormatInt(p.TermSeconds, 10)
	case filterSavingsType:
		got = p.PlanType
	case filterPaymentOption:
		got = p.PaymentOption
	default:
		return true
	}

	return slices.Contains(attr.Values, got)
}

// validateOfferingFilter rejects a filter name outside the closed
// SavingsPlanOfferingFilterAttribute enum (region | instanceFamily), so a typo
// such as "instancefamily" fails instead of matching every offering.
func validateOfferingFilter(f *driver.OfferingFilter) error {
	for _, attr := range f.Attrs {
		if attr.Name != driver.PropRegion && attr.Name != driver.PropInstanceFamily {
			return cerrors.Newf(cerrors.InvalidArgument,
				"invalid filter name %q: must be one of [region, instanceFamily]", attr.Name)
		}
	}

	return nil
}

// offeringMatches reports whether offering o satisfies the filter.
func offeringMatches(f *driver.OfferingFilter, o *driver.Offering) bool {
	dims := []struct {
		list []string
		got  string
	}{
		{f.IDs, o.ID},
		{f.PlanTypes, o.PlanType},
		{f.PaymentOptions, o.PaymentOption},
		{f.Currencies, driver.CurrencyUSD},
		{f.Descriptions, o.Description},
		{f.ServiceCodes, o.ServiceCode},
		{f.UsageTypes, o.UsageType},
		{f.Operations, o.Operation},
	}

	for _, d := range dims {
		if !inList(d.list, d.got) {
			return false
		}
	}

	if len(f.Durations) > 0 && !slices.Contains(f.Durations, o.DurationSecs) {
		return false
	}

	if f.ProductType != "" && !slices.Contains(o.ProductTypes, f.ProductType) {
		return false
	}

	props := o.Properties()

	for _, attr := range f.Attrs {
		if !slices.ContainsFunc(props, func(p driver.Property) bool {
			return p.Name == attr.Name && slices.Contains(attr.Values, p.Value)
		}) {
			return false
		}
	}

	return true
}
