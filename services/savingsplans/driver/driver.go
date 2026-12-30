// Package driver defines the contract for AWS Savings Plans (API version
// 2019-06-28): the plans an account bought, the offerings it can buy, their
// rates and the plans' tags.
//
// Savings Plans is AWS-only, so Azure and GCP have no counterpart here. Plans
// belong to the account and not to a region.
package driver

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/services/cost"
)

// CurrencyUSD is the currency every offering is priced in.
const CurrencyUSD = "USD"

// SavingsPlans is the Savings Plans API of one account.
//
//cloudemu:primary
type SavingsPlans interface {
	// CreateSavingsPlan buys a plan and returns its id. A purchase time in the
	// future queues the plan. A repeated client token returns the first plan.
	// An unknown offering is NotFound.
	CreateSavingsPlan(ctx context.Context, in *CreateInput) (id string, err error)
	// DeleteQueuedSavingsPlan cancels a plan that has not started yet.
	// A plan in any other state is FailedPrecondition.
	DeleteQueuedSavingsPlan(ctx context.Context, id string) error
	// DescribeSavingsPlans returns the matching plans, ordered by id, each with
	// the state it is in now.
	DescribeSavingsPlans(ctx context.Context, f *PlanFilter) ([]Plan, error)
	// DescribeSavingsPlanRates returns the rates of one plan.
	DescribeSavingsPlanRates(ctx context.Context, id string) ([]Rate, error)
	// DescribeSavingsPlansOfferings returns the matching offerings, ordered by
	// id. An unknown filter name is InvalidArgument.
	DescribeSavingsPlansOfferings(ctx context.Context, f *OfferingFilter) ([]Offering, error)
	// DescribeSavingsPlansOfferingRates returns the rates of the named
	// offerings, or of all of them when offeringIDs is empty.
	DescribeSavingsPlansOfferingRates(ctx context.Context, offeringIDs []string) ([]OfferingRate, error)

	// ListTagsForResource returns the tags of the plan with this ARN.
	ListTagsForResource(ctx context.Context, arn string) (map[string]string, error)
	// TagResource adds tags to a plan, replacing the values of keys it has.
	TagResource(ctx context.Context, arn string, tags map[string]string) error
	// UntagResource removes tag keys from a plan. A key it lacks is ignored.
	UntagResource(ctx context.Context, arn string, keys []string) error

	// ListReportCommitments returns the plans in force at any time in
	// [start, end), for a Cost Explorer report over that window. The window
	// must end by now and start within the 13 months Cost Explorer keeps, else
	// it is InvalidArgument.
	ListReportCommitments(ctx context.Context, start, end time.Time) ([]cost.Commitment, error)
}

// CreateInput is what a plan is bought with.
type CreateInput struct {
	OfferingID           string
	Commitment           string // hourly commitment in USD, e.g. "1.5"
	ClientToken          string
	PurchaseTime         time.Time
	UpfrontPaymentAmount string
	Tags                 map[string]string
}

// Plan is one purchased Savings Plan.
type Plan struct {
	ID            string            `json:"id"`
	ARN           string            `json:"arn"`
	OfferingID    string            `json:"offeringId"`
	Commitment    string            `json:"commitment"` // hourly commitment, e.g. "1.000"
	Currency      string            `json:"currency"`
	EC2Family     string            `json:"ec2InstanceFamily,omitempty"`
	PlanType      string            `json:"planType"`
	PaymentOption string            `json:"paymentOption"`
	ProductTypes  []string          `json:"productTypes,omitempty"`
	Region        string            `json:"region"`
	Upfront       string            `json:"upfront,omitempty"`
	Recurring     string            `json:"recurring,omitempty"`
	Description   string            `json:"description,omitempty"`
	TermSeconds   int64             `json:"termSeconds"`
	Start         time.Time         `json:"start"`
	End           time.Time         `json:"end"`
	State         string            `json:"state"`
	Tags          map[string]string `json:"tags,omitempty"`
}

// Offering is one entry of the catalog a plan is bought from. The plan takes
// the offering's type, term, payment option and products.
type Offering struct {
	ID            string
	Description   string
	DurationSecs  int64
	PaymentOption string
	PlanType      string
	ProductTypes  []string
	ServiceCode   string
	UsageType     string
	Operation     string
	EC2Family     string
	// Region is the region an EC2Instance offering is sold for. Compute and
	// SageMaker offerings cover every region and have none.
	Region string
}

// Names of the offering and rate properties.
const (
	PropRegion         = "region"
	PropInstanceFamily = "instanceFamily"
	PropInstanceType   = "instanceType"
)

// Property is one name and value that narrows an offering or a rate.
type Property struct {
	Name  string
	Value string
}

// Properties returns the region and instance family an offering is limited
// to; an offering that covers every region has none.
func (o *Offering) Properties() []Property {
	var out []Property

	if o.Region != "" {
		out = append(out, Property{Name: PropRegion, Value: o.Region})
	}

	if o.EC2Family != "" {
		out = append(out, Property{Name: PropInstanceFamily, Value: o.EC2Family})
	}

	return out
}

// Rate is the price of one kind of usage under a plan.
type Rate struct {
	Currency    string
	Operation   string
	ProductType string
	Rate        string
	ServiceCode string
	Unit        string
	UsageType   string
	Properties  []Property
}

// OfferingRate is the price of one kind of usage under an offering.
type OfferingRate struct {
	Offering Offering
	Rate     Rate
}

// Filter is one attribute filter: the attribute must have one of the values.
type Filter struct {
	Name   string
	Values []string
}

// PlanFilter selects plans. A plan matches when every list that is not empty
// has its value.
type PlanFilter struct {
	IDs    []string
	ARNs   []string
	States []string
	Attrs  []Filter
}

// OfferingFilter selects offerings. An offering matches when every field that
// is not empty has its value.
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
