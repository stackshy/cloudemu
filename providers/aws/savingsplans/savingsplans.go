// Package savingsplans holds the account's AWS Savings Plans: the purchased
// plans, the client-token index that makes CreateSavingsPlan idempotent and
// the seeded offering catalog. Savings Plans are account-wide, so one Mock is
// shared by every region. The Mock also feeds purchased commitments to the
// billing engine (services/cost).
package savingsplans

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/cost"
	"github.com/stackshy/cloudemu/v2/services/savingsplans/driver"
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

// reportRetentionMonths is how far back a Cost Explorer report may start.
const reportRetentionMonths = 13

const dayDuration = 24 * time.Hour

var _ driver.SavingsPlans = (*Mock)(nil)

// Mock is the account's Savings Plans state: the plans and the client-token
// index, both saved by Snapshot, and the offering catalog, which never changes.
type Mock struct {
	mu        sync.Mutex
	clock     config.Clock
	accountID string
	region    string

	plans     *memstore.Store[driver.Plan]
	offerings []driver.Offering
	byToken   map[string]string // client token -> plan id
}

// New returns an account with no plans and the offering catalog of opts'
// region.
func New(opts *config.Options) *Mock {
	return &Mock{
		clock:     opts.Clock,
		accountID: opts.AccountID,
		region:    opts.Region,
		plans:     memstore.New[driver.Plan](),
		offerings: seedOfferings(opts.Region),
		byToken:   map[string]string{},
	}
}

// CreateSavingsPlan buys a plan and returns its id. A purchase time in the
// future queues the plan. A repeated client token returns the first plan.
func (s *Mock) CreateSavingsPlan(_ context.Context, in *driver.CreateInput) (string, error) {
	off, ok := s.findOffering(in.OfferingID)
	if !ok {
		// CreateSavingsPlan documents ResourceNotFoundException (not
		// ValidationException) for an unknown offering.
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

	s.plans.Set(id, driver.Plan{
		ID:            id,
		ARN:           s.planARN(id),
		OfferingID:    off.ID,
		Commitment:    in.Commitment,
		Currency:      driver.CurrencyUSD,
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
		Tags:          maps.Clone(in.Tags),
	})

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
func effectiveState(p *driver.Plan, now time.Time) string {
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

// DeleteQueuedSavingsPlan cancels a plan that has not started yet.
func (s *Mock) DeleteQueuedSavingsPlan(_ context.Context, id string) error {
	now := s.clock.Now().UTC()

	found, err := s.plans.Mutate(id, func(p *driver.Plan) error {
		if state := effectiveState(p, now); state != stateQueued {
			return cerrors.Newf(cerrors.FailedPrecondition, "savings plan %s is %s, not queued", id, state)
		}

		p.State = stateQueuedDeleted

		return nil
	})
	if err != nil {
		return err
	}

	if !found {
		return planNotFound(id)
	}

	return nil
}

// DescribeSavingsPlans returns the matching plans, ordered by id. The state
// of each comes from the clock; a read never changes a stored plan.
func (s *Mock) DescribeSavingsPlans(_ context.Context, f *driver.PlanFilter) ([]driver.Plan, error) {
	all := s.plans.SortedValues()
	now := s.clock.Now().UTC()
	out := make([]driver.Plan, 0, len(all))

	for i := range all {
		state := effectiveState(&all[i], now)
		if !planMatches(f, &all[i], state) {
			continue
		}

		view := all[i].Clone()
		view.State = state
		out = append(out, view)
	}

	return out, nil
}

// ListTagsForResource returns the tags of the plan with this ARN.
func (s *Mock) ListTagsForResource(_ context.Context, arn string) (map[string]string, error) {
	p, err := s.byARN(arn)
	if err != nil {
		return nil, err
	}

	tags := make(map[string]string, len(p.Tags))
	maps.Copy(tags, p.Tags)

	return tags, nil
}

// TagResource adds tags to a plan, replacing the values of keys it has.
func (s *Mock) TagResource(_ context.Context, arn string, tags map[string]string) error {
	if err := validateTags(tags); err != nil {
		return err
	}

	return s.updateTags(arn, func(stored map[string]string) { maps.Copy(stored, tags) })
}

// UntagResource removes tag keys from a plan. A key it lacks is ignored.
func (s *Mock) UntagResource(_ context.Context, arn string, keys []string) error {
	return s.updateTags(arn, func(stored map[string]string) {
		for _, k := range keys {
			delete(stored, k)
		}
	})
}

func (s *Mock) updateTags(arn string, edit func(stored map[string]string)) error {
	p, err := s.byARN(arn)
	if err != nil {
		return err
	}

	// A plan is never removed, so the one just found is still there.
	_, err = s.plans.Mutate(p.ID, func(stored *driver.Plan) error {
		if stored.Tags == nil {
			stored.Tags = map[string]string{}
		}

		edit(stored.Tags)

		return nil
	})

	return err
}

func planNotFound(ref string) error {
	return cerrors.Newf(cerrors.NotFound, "savings plan not found: %s", ref)
}

// byARN returns the plan with this ARN, whose last part is the plan's id.
func (s *Mock) byARN(arn string) (driver.Plan, error) {
	p, ok := s.plans.Get(arn[strings.LastIndex(arn, "/")+1:])
	if !ok || p.ARN != arn {
		return driver.Plan{}, planNotFound(arn)
	}

	return p, nil
}

func (s *Mock) planARN(id string) string {
	// Savings Plan ARNs are global (no region segment):
	// arn:aws:savingsplans::<account>:savingsplan/<id>.
	return idgen.AWSARN("savingsplans", "", s.accountID, "savingsplan/"+id)
}

// ListActive satisfies cost.Commitments: it returns the plans active at one
// instant, in the shape the billing engine amortizes.
func (s *Mock) ListActive(_ context.Context, at time.Time) ([]cost.Commitment, error) {
	return s.commitments(func(p *driver.Plan) bool { return effectiveState(p, at) == stateActive }), nil
}

// ListReportCommitments returns the plans in force at any time in
// [start, end), so a report over a past window sees the plans that started or
// ended inside it. A plan deleted while queued never took effect.
func (s *Mock) ListReportCommitments(_ context.Context, start, end time.Time) ([]cost.Commitment, error) {
	if err := s.validateReportWindow(start, end); err != nil {
		return nil, err
	}

	return s.commitments(func(p *driver.Plan) bool {
		return p.State != stateQueuedDeleted && p.Start.Before(end) && p.End.After(start)
	}), nil
}

// validateReportWindow applies the limits of a Cost Explorer TimePeriod: it
// is not empty, does not reach into the future and starts within the 13
// months of data Cost Explorer keeps.
// https://docs.aws.amazon.com/aws-cost-management/latest/APIReference/API_GetSavingsPlansCoverage.html
func (s *Mock) validateReportWindow(start, end time.Time) error {
	now := s.clock.Now().UTC()

	switch {
	case !end.After(start):
		return cerrors.New(cerrors.InvalidArgument, "TimePeriod End must be after Start")
	case end.After(now):
		return cerrors.New(cerrors.InvalidArgument, "TimePeriod End must be before the current date")
	case start.Before(now.AddDate(0, -reportRetentionMonths, 0).Truncate(dayDuration)):
		return cerrors.Newf(cerrors.InvalidArgument,
			"TimePeriod Start must be within %d months of the current date", reportRetentionMonths)
	default:
		return nil
	}
}

// commitments returns the plans keep accepts, ordered by id.
func (s *Mock) commitments(keep func(*driver.Plan) bool) []cost.Commitment {
	all := s.plans.SortedValues()
	out := make([]cost.Commitment, 0, len(all))

	for i := range all {
		if !keep(&all[i]) {
			continue
		}

		if c, ok := commitmentOf(&all[i]); ok {
			out = append(out, c)
		}
	}

	return out
}

// commitmentOf normalizes a plan to the provider-agnostic cost.Commitment. It
// reports false when the stored hourly commitment is not a number.
func commitmentOf(p *driver.Plan) (cost.Commitment, bool) {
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
