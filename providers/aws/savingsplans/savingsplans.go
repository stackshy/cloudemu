// Package savingsplans holds the account's AWS Savings Plans: the purchased
// plans, the client-token index that makes CreateSavingsPlan idempotent and
// the seeded offering catalog. Savings Plans are account-wide, so one Mock is
// shared by every region. The Mock also feeds purchased commitments to the
// billing engine (services/cost).
package savingsplans

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/cost"
)

// Savings Plan lifecycle states (a subset of the SavingsPlanState enum). A plan
// purchased for immediate effect lands active; one with a future purchaseTime is
// queued until then; DeleteQueuedSavingsPlan moves a queued plan to
// queued-deleted. The emulator settles payment instantly, so no plan lingers in
// payment-pending.
const (
	stateActive        = "active"
	stateQueued        = "queued"
	stateQueuedDeleted = "queued-deleted"
	stateRetired       = "retired"
)

// Savings Plan types (SavingsPlanType enum).
const (
	planTypeCompute     = "Compute"
	planTypeEC2Instance = "EC2Instance"
	planTypeSageMaker   = "SageMaker"
)

// Payment options (SavingsPlanPaymentOption enum).
const (
	paymentAllUpfront     = "All Upfront"
	paymentPartialUpfront = "Partial Upfront"
	paymentNoUpfront      = "No Upfront"
)

// CurrencyUSD is the only currency the seeded catalog prices in.
const CurrencyUSD = "USD"

// Catalog values shared by the Compute offerings.
const (
	serviceCodeComputeSP = "ComputeSavingsPlans"
	operationHourly      = "Hourly"
	productEC2           = "EC2"
)

// Term durations in seconds: a one-year and a three-year commitment.
const (
	termOneYear   = int64(365 * 24 * 60 * 60)
	termThreeYear = 3 * termOneYear
)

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

// Offering is one entry in the seeded DescribeSavingsPlansOfferings catalog. A
// CreateSavingsPlan request names an offering by id; the plan inherits the
// offering's type, term, payment option and product mix.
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
	// Region is the region an EC2Instance offering is scoped to. Compute and
	// SageMaker offerings span regions and carry no region property.
	Region string
}

// Mock is the account's Savings Plans state. The plan set is a memstore.Store
// and the client-token index makes CreateSavingsPlan idempotent; both are
// saved by Snapshot. The offering catalog is static, seeded at New.
type Mock struct {
	mu        sync.Mutex
	clock     config.Clock
	accountID string
	region    string

	plans     *memstore.Store[*Plan]
	offerings []Offering
	byToken   map[string]string // clientToken -> savingsPlanId, for idempotency
}

// New returns the Savings Plans state with the offering catalog seeded for
// opts' region.
func New(opts *config.Options) *Mock {
	return &Mock{
		clock:     opts.Clock,
		accountID: opts.AccountID,
		region:    opts.Region,
		plans:     memstore.New[*Plan](),
		offerings: seedOfferings(opts.Region),
		byToken:   map[string]string{},
	}
}

// computeProducts are the products a Compute Savings Plan covers.
func computeProducts() []string { return []string{productEC2, "Fargate", "Lambda"} }

// seedOfferings returns a representative Savings Plans offering catalog spanning
// the Compute / EC2Instance / SageMaker plan types, both term lengths and all
// three payment options. The EC2Instance offering is scoped to region (an EC2
// Instance Savings Plan is bought per instance family per region), which is what
// its region / instanceFamily offering properties report.
func seedOfferings(region string) []Offering {
	return []Offering{
		{
			ID: "sp-offering-compute-1yr-no", Description: "Compute Savings Plan, 1 year, No Upfront",
			DurationSecs: termOneYear, PaymentOption: paymentNoUpfront, PlanType: planTypeCompute,
			ProductTypes: computeProducts(), ServiceCode: serviceCodeComputeSP,
			UsageType: "ComputeSP:1yrNoUpfront", Operation: operationHourly,
		},
		{
			ID: "sp-offering-compute-3yr-all", Description: "Compute Savings Plan, 3 year, All Upfront",
			DurationSecs: termThreeYear, PaymentOption: paymentAllUpfront, PlanType: planTypeCompute,
			ProductTypes: computeProducts(), ServiceCode: serviceCodeComputeSP,
			UsageType: "ComputeSP:3yrAllUpfront", Operation: operationHourly,
		},
		{
			ID: "sp-offering-ec2-1yr-partial", Description: "EC2 Instance Savings Plan, 1 year, Partial Upfront",
			DurationSecs: termOneYear, PaymentOption: paymentPartialUpfront, PlanType: planTypeEC2Instance,
			ProductTypes: []string{productEC2}, ServiceCode: "AmazonEC2", UsageType: "EC2SP:1yrPartialUpfront",
			Operation: "RunInstances", EC2Family: "m5", Region: region,
		},
		{
			ID: "sp-offering-sagemaker-1yr-no", Description: "SageMaker Savings Plan, 1 year, No Upfront",
			DurationSecs: termOneYear, PaymentOption: paymentNoUpfront, PlanType: planTypeSageMaker,
			ProductTypes: []string{"SageMaker"}, ServiceCode: "AmazonSageMaker",
			UsageType: "SageMakerSP:1yrNoUpfront", Operation: "RunTrainingJob",
		},
	}
}

// findOffering returns the seeded offering with the given id.
func (s *Mock) findOffering(id string) (*Offering, bool) {
	for i := range s.offerings {
		if s.offerings[i].ID == id {
			return &s.offerings[i], true
		}
	}

	return nil, false
}

// CreateInput is a normalized CreateSavingsPlan request.
type CreateInput struct {
	OfferingID           string
	Commitment           string
	ClientToken          string
	PurchaseTime         time.Time
	UpfrontPaymentAmount string
	Tags                 map[string]string
}

// Create purchases a Savings Plan against a seeded offering. A future
// purchaseTime queues the plan (state queued, effective from that time);
// otherwise it is immediately active. clientToken makes the call idempotent: a
// repeated token returns the plan already created for it. The commitment is the
// caller's hourly dollar commitment; upfront is echoed back when supplied.
func (s *Mock) Create(in *CreateInput) (string, error) {
	off, ok := s.findOffering(in.OfferingID)
	if !ok {
		// CreateSavingsPlan documents ResourceNotFoundException (not
		// ValidationException) for an unknown PlanOfferingId.
		return "", cerrors.Newf(cerrors.NotFound, "offering not found: %s", in.OfferingID)
	}

	if err := validateCommitment(in.Commitment); err != nil {
		return "", err
	}

	if err := validateTags(in.Tags); err != nil {
		return "", err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if in.ClientToken != "" {
		if id, seen := s.byToken[in.ClientToken]; seen {
			return id, nil
		}
	}

	now := s.clock.Now().UTC()
	start := now
	state := stateActive

	if in.PurchaseTime.After(now) {
		start = in.PurchaseTime.UTC()
		state = stateQueued
	}

	id := idgen.UUID()
	plan := &Plan{
		ID:            id,
		ARN:           s.planARN(id),
		OfferingID:    off.ID,
		Commitment:    in.Commitment,
		Currency:      CurrencyUSD,
		EC2Family:     off.EC2Family,
		PlanType:      off.PlanType,
		PaymentOption: off.PaymentOption,
		ProductTypes:  slices.Clone(off.ProductTypes),
		Region:        s.region,
		Upfront:       in.UpfrontPaymentAmount,
		Recurring:     recurringFor(off.PaymentOption),
		Description:   off.Description,
		TermSeconds:   off.DurationSecs,
		Start:         start,
		End:           start.Add(time.Duration(off.DurationSecs) * time.Second),
		State:         state,
		Tags:          copyTags(in.Tags),
	}

	s.plans.Set(id, plan)

	if in.ClientToken != "" {
		s.byToken[in.ClientToken] = id
	}

	return id, nil
}

// effectiveState resolves a plan's current state from the clock rather than a
// value frozen at creation: a plan is queued until its Start, active in
// [Start, End), and retired at or after End. The queued-deleted lifecycle is
// terminal and sticky (a plan deleted while queued stays queued-deleted and
// never becomes active), so it (and any other stored non-time state such as a
// payment-pending/failed marker, were one modeled) short-circuits the time rule.
func effectiveState(p *Plan, now time.Time) string {
	if p.State == stateQueuedDeleted {
		return stateQueuedDeleted
	}

	switch {
	case now.Before(p.Start):
		return stateQueued
	case now.Before(p.End):
		return stateActive
	default:
		return stateRetired
	}
}

// recurringFor reports the recurring payment amount a payment option carries.
// Only Partial Upfront bills a recurring hourly charge in this model; the seeded
// catalog leaves the concrete figure to the caller's commitment, so a nominal
// marker keeps the field non-empty for Partial while All/No Upfront omit it.
func recurringFor(paymentOption string) string {
	if paymentOption == paymentPartialUpfront {
		return "0.0"
	}

	return ""
}

// DeleteQueued moves a queued plan to queued-deleted. A plan that is not queued
// cannot be deleted this way, matching DeleteQueuedSavingsPlan.
func (s *Mock) DeleteQueued(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	plan, ok := s.plans.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "savings plan not found: %s", id)
	}

	if state := effectiveState(plan, s.clock.Now().UTC()); state != stateQueued {
		return cerrors.Newf(cerrors.FailedPrecondition, "savings plan %s is %s, not queued", id, state)
	}

	updated := plan.clone()
	updated.State = stateQueuedDeleted
	s.plans.Set(id, updated)

	return nil
}

// Describe returns the plans matching the filter, in ascending id order for
// deterministic output. Each returned plan is a copy whose State is the
// clock-derived effective state (queued/active/retired unless terminally
// queued-deleted), so DescribeSavingsPlans reflects lifecycle transitions
// without any stored state ever being mutated on a read.
func (s *Mock) Describe(f *PlanFilter) []*Plan {
	all := s.plans.All()
	now := s.clock.Now().UTC()
	out := make([]*Plan, 0, len(all))

	for _, p := range all {
		state := effectiveState(p, now)
		if !f.matches(p, state) {
			continue
		}

		view := p.clone()
		view.State = state
		out = append(out, view)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out
}

// DescribeOfferings returns the seeded catalog offerings matching the filter, in
// ascending offering-id order (the key the nextToken cursor pages on). A filter
// name outside the documented enum is a ValidationException.
func (s *Mock) DescribeOfferings(f *OfferingFilter) ([]*Offering, error) {
	if err := f.validate(); err != nil {
		return nil, err
	}

	out := make([]*Offering, 0, len(s.offerings))

	for i := range s.offerings {
		if f.matches(&s.offerings[i]) {
			o := s.offerings[i].clone()
			out = append(out, &o)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out, nil
}

// Offerings returns a copy of the seeded catalog.
func (s *Mock) Offerings() []Offering {
	out := make([]Offering, len(s.offerings))
	for i := range s.offerings {
		out[i] = s.offerings[i].clone()
	}

	return out
}

// Tags returns a copy of a plan's tags; ok is false when the plan is unknown.
func (s *Mock) Tags(arn string) (map[string]string, bool) {
	p, ok := s.byARN(arn)
	if !ok {
		return nil, false
	}

	return copyTags(p.Tags), true
}

// Tag merges tags onto the plan named by arn.
func (s *Mock) Tag(arn string, tags map[string]string) error {
	if err := validateTags(tags); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	p, ok := s.byARN(arn)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "savings plan not found: %s", arn)
	}

	updated := p.clone()
	if updated.Tags == nil {
		updated.Tags = map[string]string{}
	}

	for k, v := range tags {
		updated.Tags[k] = v
	}

	s.plans.Set(p.ID, updated)

	return nil
}

// Untag removes the named tag keys from the plan named by arn.
func (s *Mock) Untag(arn string, keys []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	p, ok := s.byARN(arn)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "savings plan not found: %s", arn)
	}

	updated := p.clone()
	for _, k := range keys {
		delete(updated.Tags, k)
	}

	s.plans.Set(p.ID, updated)

	return nil
}

// byARN finds a plan by its ARN. Callers never change the returned plan; they
// store a changed copy.
func (s *Mock) byARN(arn string) (*Plan, bool) {
	for _, p := range s.plans.All() {
		if p.ARN == arn {
			return p, true
		}
	}

	return nil, false
}

func (s *Mock) planARN(id string) string {
	// Savings Plan ARNs are global (no region segment):
	// arn:aws:savingsplans::<account>:savingsplan/<id>.
	return idgen.AWSARN("savingsplans", "", s.accountID, "savingsplan/"+id)
}

// ListActive satisfies cost.Commitments: it returns every Savings Plan whose
// clock-derived effective state at instant at is active, normalized to the
// provider-agnostic cost.Commitment shape the billing engine amortizes. State is
// resolved from at (not creation), so a plan bought with a future purchaseTime
// starts feeding commitments once at reaches its Start, and an expired plan drops
// out at its End. A later Cost Explorer coverage/utilization handler
// (billing-parity step 3) reads real purchased commitments through this.
func (s *Mock) ListActive(_ context.Context, at time.Time) ([]cost.Commitment, error) {
	all := s.plans.All()
	out := make([]cost.Commitment, 0, len(all))

	for _, p := range all {
		if effectiveState(p, at) != stateActive {
			continue
		}

		if c, ok := p.commitment(); ok {
			out = append(out, c)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out, nil
}

// ListOverlapping satisfies cost.RangeCommitments: it returns every purchased
// plan whose term [Start, End) intersects [start, end), whatever its state at any
// single instant, so a Cost Explorer report over a past window sees plans bought
// or expired inside it. A plan deleted while still queued never took effect and
// is excluded.
func (s *Mock) ListOverlapping(_ context.Context, start, end time.Time) ([]cost.Commitment, error) {
	all := s.plans.All()
	out := make([]cost.Commitment, 0, len(all))

	for _, p := range all {
		if p.State == stateQueuedDeleted || !p.Start.Before(end) || !p.End.After(start) {
			continue
		}

		if c, ok := p.commitment(); ok {
			out = append(out, c)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out, nil
}

// commitment normalizes the plan to the provider-agnostic cost.Commitment. It
// reports false when the stored hourly commitment is not a number.
func (p *Plan) commitment() (cost.Commitment, bool) {
	hourly, err := strconv.ParseFloat(p.Commitment, 64)
	if err != nil {
		return cost.Commitment{}, false
	}

	attrs := map[string]string{
		cost.AttrARN:           p.ARN,
		cost.AttrPlanType:      cePlanType(p.PlanType),
		cost.AttrPaymentOption: cePaymentOption(p.PaymentOption),
	}

	var family, region string

	if p.EC2Family != "" {
		attrs[cost.AttrInstanceFamily] = p.EC2Family
		// An EC2 Instance plan only covers its family in its region; Compute
		// plans are unrestricted.
		family, region = p.EC2Family, p.Region
	}

	if p.Upfront != "" {
		attrs[cost.AttrUpfrontUSD] = p.Upfront
	}

	return cost.Commitment{
		ID:                  p.ID,
		Provider:            "aws",
		Kind:                cost.KindSavingsPlan,
		Scope:               p.Region,
		HourlyCommitmentUSD: hourly,
		Start:               p.Start,
		End:                 p.End,
		InstanceFamily:      family,
		Region:              region,
		Attributes:          attrs,
	}, true
}

// cePlanType maps a plan type to the Cost Explorer SAVINGS_PLANS_TYPE value.
func cePlanType(planType string) string {
	switch planType {
	case planTypeEC2Instance:
		return "EC2_INSTANCE_SP"
	case planTypeSageMaker:
		return "SAGEMAKER_SP"
	default:
		return "COMPUTE_SP"
	}
}

// cePaymentOption maps a payment option to the Cost Explorer PAYMENT_OPTION
// value.
func cePaymentOption(option string) string {
	switch option {
	case paymentAllUpfront:
		return "ALL_UPFRONT"
	case paymentPartialUpfront:
		return "PARTIAL_UPFRONT"
	default:
		return "NO_UPFRONT"
	}
}

func (p *Plan) clone() *Plan {
	out := *p
	out.ProductTypes = slices.Clone(p.ProductTypes)
	out.Tags = copyTags(p.Tags)

	return &out
}

func (o *Offering) clone() Offering {
	out := *o
	out.ProductTypes = slices.Clone(o.ProductTypes)

	return out
}

func copyTags(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}

	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}

	return out
}
