package elbv2

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

func i32(v int32) *int32 { return &v }

func TestCapacityReservation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	lb := createTestLB(m)

	empty, err := m.DescribeCapacityReservation(ctx, lb.ARN)
	requireNoError(t, err)

	if empty.MinUnits != 0 || len(empty.Zones) == 0 || empty.DecreaseRequestsRemaining != dailyCapacityDecreases {
		t.Fatalf("empty reservation = %+v", empty)
	}

	got, err := m.ModifyCapacityReservation(ctx, lb.ARN, i32(400), false)
	requireNoError(t, err)

	if got.MinUnits != 400 || got.LastModified.IsZero() {
		t.Fatalf("modified = %+v", got)
	}

	var total float64
	for _, z := range got.Zones {
		total += z.EffectiveUnits

		if z.State != capacityStateProvisoned {
			t.Fatalf("zone state = %s", z.State)
		}
	}

	if total != 400 {
		t.Fatalf("effective units sum = %v, want 400", total)
	}

	dec, err := m.ModifyCapacityReservation(ctx, lb.ARN, i32(200), false)
	requireNoError(t, err)

	if dec.DecreaseRequestsRemaining != dailyCapacityDecreases-1 {
		t.Fatalf("decreases remaining = %d", dec.DecreaseRequestsRemaining)
	}

	reset, err := m.ModifyCapacityReservation(ctx, lb.ARN, nil, true)
	requireNoError(t, err)

	if reset.MinUnits != 0 {
		t.Fatalf("after reset = %+v", reset)
	}
}

func TestCapacityReservationErrors(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	lb := createTestLB(m)

	gw, err := m.CreateLoadBalancer(ctx, driver.LBConfig{Name: "gw", Type: "gateway", Subnets: []string{"subnet-1"}})
	requireNoError(t, err)

	if _, err = m.DescribeCapacityReservation(ctx, "arn:nope"); cerrors.ReasonOf(err) != driver.ELBReasonLoadBalancerNotFound {
		t.Fatalf("describe unknown: %v", err)
	}

	tests := []struct {
		name  string
		arn   string
		units *int32
		reset bool
		code  string
	}{
		{"unknown lb", "arn:nope", i32(100), false, driver.ELBReasonLoadBalancerNotFound},
		{"below minimum", lb.ARN, i32(99), false, driver.ELBReasonInvalidConfigurationRequest},
		{"above maximum", lb.ARN, i32(15001), false, driver.ELBReasonCapacityUnitsLimitExceeded},
		{"gateway below zonal minimum", gw.ARN, i32(2749), false, driver.ELBReasonInvalidConfigurationRequest},
		{"neither", lb.ARN, nil, false, "invalid"},
		{"both", lb.ARN, i32(100), true, "invalid"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := m.ModifyCapacityReservation(ctx, tc.arn, tc.units, tc.reset)

			if tc.code == "invalid" {
				if !errors.IsInvalidArgument(err) {
					t.Fatalf("err = %v, want InvalidArgument", err)
				}

				return
			}

			if cerrors.ReasonOf(err) != tc.code {
				t.Fatalf("err = %v, want %s", err, tc.code)
			}
		})
	}
}

func TestCapacityReservationPendingAndDecreaseLimit(t *testing.T) {
	ctx := context.Background()
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"),
		config.WithAccountID("123456789012"), config.WithAsyncSettle()))
	lb := createTestLB(m)

	got, err := m.ModifyCapacityReservation(ctx, lb.ARN, i32(5000), false)
	requireNoError(t, err)

	if got.Zones[0].State != capacityStatePending {
		t.Fatalf("zone state = %s, want pending", got.Zones[0].State)
	}

	if _, err = m.ModifyCapacityReservation(ctx, lb.ARN, i32(4000), false); cerrors.ReasonOf(err) != driver.ELBReasonCapacityReservationPending {
		t.Fatalf("modify while pending: %v", err)
	}

	units := int32(5000)

	for i := 0; i < dailyCapacityDecreases; i++ {
		fc.Advance(time.Minute)

		units--
		_, err = m.ModifyCapacityReservation(ctx, lb.ARN, i32(units), false)
		requireNoError(t, err)
	}

	fc.Advance(time.Minute)

	if _, err = m.ModifyCapacityReservation(ctx, lb.ARN, i32(units-1), false); cerrors.ReasonOf(err) != driver.ELBReasonCapacityDecreaseLimitExceeded {
		t.Fatalf("decrease limit err = %v", err)
	}

	// The allowance resets the next day.
	fc.Advance(24 * time.Hour)

	_, err = m.ModifyCapacityReservation(ctx, lb.ARN, i32(units-1), false)
	requireNoError(t, err)

	requireNoError(t, m.DeleteLoadBalancer(ctx, lb.ARN))

	if len(m.capacity) != 0 {
		t.Fatal("reservation outlived its load balancer")
	}
}

func TestCapacityReservationLimitsByType(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	nlb, err := m.CreateLoadBalancer(ctx, driver.LBConfig{Name: "nlb", Type: "network", Subnets: []string{"subnet-1", "subnet-2"}})
	requireNoError(t, err)

	// Two Availability Zones: the NLB limits scale per zone.
	stored, _ := m.lbs.Get(nlb.ARN)
	stored.SubnetAZs = map[string]string{"subnet-1": "us-east-1a", "subnet-2": "us-east-1b"}
	m.lbs.Set(nlb.ARN, stored)

	gw, err := m.CreateLoadBalancer(ctx, driver.LBConfig{Name: "gw", Type: "gateway", Subnets: []string{"subnet-1"}})
	requireNoError(t, err)

	tests := []struct {
		name  string
		arn   string
		units int32
		code  string
	}{
		{"nlb alb minimum rejected", nlb.ARN, 100, driver.ELBReasonInvalidConfigurationRequest},
		{"nlb below two-zone minimum", nlb.ARN, 5499, driver.ELBReasonInvalidConfigurationRequest},
		{"nlb above two-zone maximum", nlb.ARN, 90001, driver.ELBReasonCapacityUnitsLimitExceeded},
		{"nlb above alb maximum accepted", nlb.ARN, 20000, ""},
		{"gateway accepted", gw.ARN, 2750, ""},
		{"gateway has no per-lb maximum", gw.ARN, 200000, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m.capSettle.Clear(tc.arn)

			got, err := m.ModifyCapacityReservation(ctx, tc.arn, i32(tc.units), false)
			if tc.code != "" {
				if cerrors.ReasonOf(err) != tc.code {
					t.Fatalf("err = %v, want %s", err, tc.code)
				}

				return
			}

			requireNoError(t, err)

			if got.MinUnits != tc.units {
				t.Fatalf("min units = %d, want %d", got.MinUnits, tc.units)
			}
		})
	}
}
