package driver

import (
	"context"
	"time"
)

// Reserved Instance states (a subset of the EC2 ReservedInstanceState enum).
const (
	ReservedInstanceStateActive  = "active"
	ReservedInstanceStateQueued  = "queued"
	ReservedInstanceStateRetired = "retired"
)

// ReservedInstancesOffering is one entry of the offering catalog a purchase
// names by id.
type ReservedInstancesOffering struct {
	ID                 string
	InstanceType       string
	AvailabilityZone   string // empty for a regional offering
	Scope              string // "Region" or "Availability Zone"
	Duration           int64  // term in seconds
	FixedPrice         float64
	UsagePrice         float64
	RecurringHourly    float64
	CurrencyCode       string
	ProductDescription string
	InstanceTenancy    string
	OfferingClass      string // "standard" or "convertible"
	OfferingType       string // "All Upfront", "Partial Upfront" or "No Upfront"
	Marketplace        bool
	PricingTiers       []ReservedInstancesPricingTier
}

// ReservedInstancesPricingTier is one volume-discount row of an offering: how
// many reservations are available at the given per-instance price.
type ReservedInstancesPricingTier struct {
	Count int32
	Price float64
}

// ReservedInstance is one purchased reservation: a billing commitment, not a
// compute resource.
type ReservedInstance struct {
	ID                 string
	OfferingID         string
	InstanceType       string
	AvailabilityZone   string
	Scope              string
	Duration           int64
	Start              time.Time
	End                time.Time
	FixedPrice         float64
	UsagePrice         float64
	RecurringHourly    float64
	InstanceCount      int32
	ProductDescription string
	InstanceTenancy    string
	OfferingClass      string
	OfferingType       string
	CurrencyCode       string
	Tags               map[string]string
	// State is one of the ReservedInstanceState values at the time of the
	// read. It follows the clock, so it is never saved.
	State string `json:"-"`
}

// PurchaseReservedInstancesOfferingInput buys InstanceCount (at least one)
// reservations of an offering.
type PurchaseReservedInstancesOfferingInput struct {
	OfferingID    string
	InstanceCount int32
	LimitPrice    *float64  // nil: no limit on the total upfront price
	PurchaseTime  time.Time // a future time queues the purchase
}

// ReservedInstancesConfiguration is one target of a modification. An empty
// field keeps the value of the source reservation.
type ReservedInstancesConfiguration struct {
	AvailabilityZone string
	InstanceCount    int32
	InstanceType     string
	Platform         string
	Scope            string
}

// ModifyReservedInstancesInput replaces the source reservations with one new
// reservation per target. A repeated ClientToken returns the first result.
type ModifyReservedInstancesInput struct {
	ClientToken          string
	ReservedInstancesIDs []string
	Targets              []ReservedInstancesConfiguration
}

// ReservedInstancesModification is one recorded modification request.
type ReservedInstancesModification struct {
	ID            string
	ClientToken   string
	Status        string
	CreateDate    time.Time
	UpdateDate    time.Time
	EffectiveDate time.Time
	SourceIDs     []string
	Results       []ReservedInstancesModificationResult
}

// ReservedInstancesModificationResult is one target of a modification and the
// reservation created for it.
type ReservedInstancesModificationResult struct {
	ReservedInstancesID string
	AvailabilityZone    string
	InstanceCount       int32
	InstanceType        string
	Platform            string
	Scope               string
}

// ReservedInstances is an optional AWS-only capability for EC2 Reserved Instances.
// Discovered by type assertion.
type ReservedInstances interface {
	// DescribeReservedInstancesOfferings returns the offering catalog.
	DescribeReservedInstancesOfferings(ctx context.Context) ([]ReservedInstancesOffering, error)
	// PurchaseReservedInstancesOffering returns the new reservation's id.
	PurchaseReservedInstancesOffering(ctx context.Context, input PurchaseReservedInstancesOfferingInput) (string, error)
	// DescribeReservedInstances returns every reservation in id order.
	DescribeReservedInstances(ctx context.Context) ([]ReservedInstance, error)
	// ModifyReservedInstances returns the modification's id.
	ModifyReservedInstances(ctx context.Context, input ModifyReservedInstancesInput) (string, error)
	// DescribeReservedInstancesModifications returns modifications in id order.
	// An empty list matches all; ids and clientTokens must both match.
	DescribeReservedInstancesModifications(ctx context.Context, ids, clientTokens []string) ([]ReservedInstancesModification, error)
}
