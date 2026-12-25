package savingsplans

import (
	"slices"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Offering property names. SavingsPlanOfferingFilterAttribute and
// SavingsPlanOfferingPropertyKey are the same closed enum: region |
// instanceFamily.
// https://docs.aws.amazon.com/savingsplans/latest/APIReference/API_SavingsPlanOfferingFilterElement.html
const (
	PropRegion         = "region"
	PropInstanceFamily = "instanceFamily"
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

// Filter is one {"name", "values"} filter element. DescribeSavingsPlans and
// the offering describes share this shape.
type Filter struct {
	Name   string   `json:"name"`
	Values []string `json:"values"`
}

// PlanFilter is a DescribeSavingsPlans predicate: explicit id/ARN/state lists
// plus attribute filters. A plan matches when it satisfies every populated
// dimension (AND across dimensions, OR within a dimension's value list).
type PlanFilter struct {
	IDs    []string
	ARNs   []string
	States []string
	Attrs  []Filter
}

// matches reports whether plan p satisfies the filter. state is the plan's
// clock-derived effective state, so the States dimension filters on the live
// lifecycle, not the value frozen at creation.
func (f *PlanFilter) matches(p *Plan, state string) bool {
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
func planAttrMatches(p *Plan, attr Filter) bool {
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

// OfferingFilter is a DescribeSavingsPlansOfferings predicate. Every populated
// dimension must match (AND across dimensions, OR within a list).
// https://docs.aws.amazon.com/savingsplans/latest/APIReference/API_DescribeSavingsPlansOfferings.html
type OfferingFilter struct {
	IDs            []string
	PlanTypes      []string
	PaymentOptions []string
	Durations      []int64
	Currencies     []string
	Descriptions   []string
	ServiceCodes   []string
	UsageTypes     []string
	Operations     []string
	ProductType    string
	Attrs          []Filter
}

// validate rejects a filters[] name outside the closed
// SavingsPlanOfferingFilterAttribute enum, so a typo (e.g. "instancefamily")
// fails instead of silently matching every offering.
func (f *OfferingFilter) validate() error {
	for _, attr := range f.Attrs {
		if attr.Name != PropRegion && attr.Name != PropInstanceFamily {
			return cerrors.Newf(cerrors.InvalidArgument,
				"invalid filter name %q: must be one of [region, instanceFamily]", attr.Name)
		}
	}

	return nil
}

// matches reports whether offering o satisfies the filter.
func (f *OfferingFilter) matches(o *Offering) bool {
	dims := []struct {
		list []string
		got  string
	}{
		{f.IDs, o.ID},
		{f.PlanTypes, o.PlanType},
		{f.PaymentOptions, o.PaymentOption},
		{f.Currencies, CurrencyUSD},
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

	for _, attr := range f.Attrs {
		got, ok := o.Properties()[attr.Name]
		if !ok || !slices.Contains(attr.Values, got) {
			return false
		}
	}

	return true
}

// Properties returns the SavingsPlanOfferingProperty set of o: region and
// instanceFamily for a region/family-scoped EC2Instance offering, none for
// region-spanning offerings.
func (o *Offering) Properties() map[string]string {
	props := map[string]string{}

	if o.Region != "" {
		props[PropRegion] = o.Region
	}

	if o.EC2Family != "" {
		props[PropInstanceFamily] = o.EC2Family
	}

	return props
}

// inList reports whether v is in list; an empty list means the dimension is
// unfiltered.
func inList(list []string, v string) bool {
	return len(list) == 0 || slices.Contains(list, v)
}
