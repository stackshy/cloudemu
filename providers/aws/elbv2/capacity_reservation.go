package elbv2

import (
	"context"
	"sort"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

var _ driver.CapacityReservationManager = (*Mock)(nil)

// Capacity reservation limits per load balancer type. ALB: at least 100 LCU in
// total and at most 15,000 per load balancer
// (https://docs.aws.amazon.com/elasticloadbalancing/latest/application/capacity-unit-reservation.html
// and the ALB quotas page). NLB and GWLB: at least 2,750 LCU per Availability
// Zone (network/ and gateway/ capacity-unit-reservation.html); NLB at most 45,000
// per Availability Zone (NLB quotas page). GWLB publishes no per-load-balancer
// maximum. The per-Region quotas (0 by default on real AWS) are not enforced, or
// the operation would be unusable locally. The daily decrease allowance is not
// published on the pages consulted; the value is a best-effort constant.
const (
	minALBCapacityUnits     = 100
	maxALBCapacityUnits     = 15000
	minZonalCapacityUnits   = 2750
	maxNLBZoneCapacityUnits = 45000
	dailyCapacityDecreases  = 10
	capacityStateProvisoned = "provisioned"
	capacityStatePending    = "pending"
)

// capacityRec is a load balancer's capacity reservation.
type capacityRec struct {
	MinUnits     int32     `json:"minUnits"`
	LastModified time.Time `json:"lastModified"`
	DecreaseDay  string    `json:"decreaseDay"`
	DecreaseUsed int32     `json:"decreaseUsed"`
}

func (m *Mock) capacityZones(lb *driver.LBInfo) []string {
	seen := map[string]struct{}{}

	for _, az := range lb.SubnetAZs {
		seen[az] = struct{}{}
	}

	zones := make([]string, 0, len(seen))
	for az := range seen {
		zones = append(zones, az)
	}

	if len(zones) == 0 {
		zones = []string{m.opts.Region + "a"}
	}

	sort.Strings(zones)

	return zones
}

func (m *Mock) capacityView(lb *driver.LBInfo, rec *capacityRec) *driver.CapacityReservation {
	now := m.opts.Clock.Now()
	zones := m.capacityZones(lb)
	state := m.capSettle.State(lb.ARN, now, capacityStateProvisoned)

	out := &driver.CapacityReservation{
		MinUnits:     rec.MinUnits,
		LastModified: rec.LastModified,
	}

	used := int32(0)
	if rec.DecreaseDay == now.UTC().Format(time.DateOnly) {
		used = rec.DecreaseUsed
	}

	out.DecreaseRequestsRemaining = dailyCapacityDecreases - used

	for _, az := range zones {
		out.Zones = append(out.Zones, driver.ZoneCapacity{
			AvailabilityZone: az,
			EffectiveUnits:   float64(rec.MinUnits) / float64(len(zones)),
			State:            state,
		})
	}

	return out
}

func lbNotFound(arn string) error {
	return cerrors.NewReasonf(cerrors.NotFound, driver.ELBReasonLoadBalancerNotFound, "Load balancer '%s' not found", arn)
}

func invalidConfig(format string, args ...any) error {
	return cerrors.NewReasonf(cerrors.InvalidArgument, driver.ELBReasonInvalidConfigurationRequest, format, args...)
}

// DescribeCapacityReservation reports a load balancer's reserved capacity.
func (m *Mock) DescribeCapacityReservation(_ context.Context, lbARN string) (*driver.CapacityReservation, error) {
	lb, ok := m.lbs.Get(lbARN)
	if !ok {
		return nil, lbNotFound(lbARN)
	}

	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	rec := m.capacity[lbARN]
	if rec == nil {
		rec = &capacityRec{}
	}

	return m.capacityView(&lb, rec), nil
}

// ModifyCapacityReservation sets or resets a load balancer's minimum capacity.
func (m *Mock) ModifyCapacityReservation(
	_ context.Context, lbARN string, minUnits *int32, reset bool,
) (*driver.CapacityReservation, error) {
	lb, ok := m.lbs.Get(lbARN)
	if !ok {
		return nil, lbNotFound(lbARN)
	}

	if (minUnits == nil) == !reset {
		return nil, errors.New(errors.InvalidArgument,
			"You must specify exactly one of MinimumLoadBalancerCapacity or ResetCapacityReservation")
	}

	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	now := m.opts.Clock.Now()

	rec := m.capacity[lbARN]
	if rec == nil {
		rec = &capacityRec{}
	}

	if !m.capSettle.Settled(lbARN, now) {
		return nil, cerrors.NewReason(cerrors.FailedPrecondition, driver.ELBReasonCapacityReservationPending,
			"There is a pending capacity reservation")
	}

	target := int32(0)
	if minUnits != nil {
		target = *minUnits
	}

	if err := checkCapacityUnits(lb.Type, len(m.capacityZones(&lb)), target, minUnits != nil); err != nil {
		return nil, err
	}

	if target < rec.MinUnits {
		if err := useDecrease(rec, now); err != nil {
			return nil, err
		}
	}

	rec.MinUnits = target
	rec.LastModified = now
	m.capacity[lbARN] = rec
	m.capSettle.Begin(lbARN, capacityStatePending, now, m.opts.SettleDuration(settle.DefaultLBSettle))

	return m.capacityView(&lb, rec), nil
}

// capacityLimits returns the minimum and maximum reservation for a load balancer
// of the given type spanning zones Availability Zones. A zero maximum means none.
func capacityLimits(lbType string, zones int) (minUnits, maxUnits int64) {
	switch lbType {
	case lbTypeNetwork:
		return int64(minZonalCapacityUnits) * int64(zones), int64(maxNLBZoneCapacityUnits) * int64(zones)
	case lbTypeGateway:
		return int64(minZonalCapacityUnits) * int64(zones), 0
	default:
		return minALBCapacityUnits, maxALBCapacityUnits
	}
}

func checkCapacityUnits(lbType string, zones int, units int32, set bool) error {
	if !set {
		return nil
	}

	minUnits, maxUnits := capacityLimits(lbType, zones)

	switch {
	case int64(units) < minUnits:
		return invalidConfig("The total capacity reservation must be at least %d LCU", minUnits)
	case maxUnits > 0 && int64(units) > maxUnits:
		return cerrors.NewReasonf(cerrors.ResourceExhausted, driver.ELBReasonCapacityUnitsLimitExceeded,
			"You cannot reserve more than %d capacity units for this load balancer", maxUnits)
	}

	return nil
}

// useDecrease spends one of the day's capacity decrease requests.
func useDecrease(rec *capacityRec, now time.Time) error {
	day := now.UTC().Format(time.DateOnly)
	if rec.DecreaseDay != day {
		rec.DecreaseDay = day
		rec.DecreaseUsed = 0
	}

	if rec.DecreaseUsed >= dailyCapacityDecreases {
		return cerrors.NewReason(cerrors.ResourceExhausted, driver.ELBReasonCapacityDecreaseLimitExceeded,
			"You have exceeded the daily capacity decrease limit for this reservation")
	}

	rec.DecreaseUsed++

	return nil
}

// deleteCapacity drops a deleted load balancer's reservation.
func (m *Mock) deleteCapacity(lbARN string) {
	m.tsMu.Lock()
	delete(m.capacity, lbARN)
	m.tsMu.Unlock()

	m.capSettle.Clear(lbARN)
}
