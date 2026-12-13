package elbv2

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

var _ driver.CapacityReservationManager = (*Mock)(nil)

// Capacity reservation limits. The 100 LCU minimum is from
// https://docs.aws.amazon.com/elasticloadbalancing/latest/application/capacity-unit-reservation.html
// and the 15,000 per-load-balancer maximum from the ALB quotas page. The
// per-Region quota (0 by default on real AWS) is not enforced, or the operation
// would be unusable locally. The daily decrease allowance is not published on the
// pages consulted; the value is a best-effort constant.
const (
	minCapacityUnits        = 100
	maxCapacityUnits        = 15000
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
	return &driver.CodedError{Code: driver.ErrCodeLoadBalancerNotFound, Message: fmt.Sprintf("Load balancer '%s' not found", arn)}
}

func invalidConfig(format string, args ...any) error {
	return &driver.CodedError{Code: driver.ErrCodeInvalidConfigurationRequest, Message: fmt.Sprintf(format, args...)}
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

	if lb.Type == lbTypeGateway {
		return nil, invalidConfig("Capacity reservations are not supported for Gateway Load Balancers")
	}

	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	now := m.opts.Clock.Now()

	rec := m.capacity[lbARN]
	if rec == nil {
		rec = &capacityRec{}
	}

	if !m.capSettle.Settled(lbARN, now) {
		return nil, &driver.CodedError{
			Code: driver.ErrCodeCapacityReservationPending, Message: "There is a pending capacity reservation",
		}
	}

	target := int32(0)
	if minUnits != nil {
		target = *minUnits
	}

	if err := checkCapacityUnits(target, minUnits != nil); err != nil {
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

func checkCapacityUnits(units int32, set bool) error {
	switch {
	case !set:
		return nil
	case units < minCapacityUnits:
		return invalidConfig("The total capacity reservation must be at least %d LCU", minCapacityUnits)
	case units > maxCapacityUnits:
		return &driver.CodedError{
			Code:    driver.ErrCodeCapacityUnitsLimitExceeded,
			Message: fmt.Sprintf("You cannot reserve more than %d capacity units for a load balancer", maxCapacityUnits),
		}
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
		return &driver.CodedError{
			Code:    driver.ErrCodeCapacityDecreaseLimitExceeded,
			Message: "You have exceeded the daily capacity decrease limit for this reservation",
		}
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
