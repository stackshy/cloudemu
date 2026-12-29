package savingsplans

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cost"
	"github.com/stackshy/cloudemu/v2/services/savingsplans/driver"
)

const (
	storeTestAccount  = "123456789012"
	storeTestRegion   = "us-east-1"
	storeTestOffering = "sp-offering-compute-1yr-no"
)

func newTestStore(t *testing.T) (*Mock, *config.FakeClock) {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2024, time.January, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(clock), config.WithAccountID(storeTestAccount), config.WithRegion(storeTestRegion))

	return New(opts), clock
}

// describe returns the plans with the given ids, or every plan.
func describe(t *testing.T, s *Mock, ids ...string) []driver.Plan {
	t.Helper()

	plans, err := s.DescribeSavingsPlans(t.Context(), &driver.PlanFilter{IDs: ids})
	if err != nil {
		t.Fatalf("DescribeSavingsPlans: %v", err)
	}

	return plans
}

// stateOf returns the single plan's clock-derived state as DescribeSavingsPlans
// would report it, failing if the store does not hold exactly one plan.
func stateOf(t *testing.T, s *Mock) string {
	t.Helper()

	plans := describe(t, s)
	if len(plans) != 1 {
		t.Fatalf("expected 1 plan, got %d", len(plans))
	}

	return plans[0].State
}

// TestLazyStateTransitions is the regression test for the frozen-state bug: a
// plan bought for the future must transition queued -> active -> retired as the
// clock advances, and must feed cost.Commitments exactly while active.
func TestLazyStateTransitions(t *testing.T) {
	s, clock := newTestStore(t)
	future := clock.Now().Add(time.Hour)

	id, err := s.CreateSavingsPlan(t.Context(), &driver.CreateInput{
		OfferingID:   storeTestOffering,
		Commitment:   "1.500",
		PurchaseTime: future,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	// Before Start: queued, and no commitment feeds the engine.
	if got := stateOf(t, s); got != stateQueued {
		t.Fatalf("at creation: expected %q, got %q", stateQueued, got)
	}

	if commitments := listActive(t, s, clock.Now()); len(commitments) != 0 {
		t.Fatalf("queued plan must not feed commitments, got %d", len(commitments))
	}

	// Advance past Start: active, and it now feeds a commitment.
	clock.Advance(2 * time.Hour)

	if got := stateOf(t, s); got != stateActive {
		t.Fatalf("after PurchaseTime: expected %q, got %q", stateActive, got)
	}

	commitments := listActive(t, s, clock.Now())
	if len(commitments) != 1 {
		t.Fatalf("active plan must feed exactly 1 commitment, got %d", len(commitments))
	}

	if commitments[0].ID != id {
		t.Fatalf("commitment id mismatch: %q != %q", commitments[0].ID, id)
	}

	if commitments[0].HourlyCommitmentUSD != 1.5 {
		t.Fatalf("commitment hourly mismatch: %v", commitments[0].HourlyCommitmentUSD)
	}

	// Advance past End (the plan's one-year term): retired, and it drops out.
	clock.Advance(2 * 365 * 24 * time.Hour)

	if got := stateOf(t, s); got != stateRetired {
		t.Fatalf("after term end: expected %q, got %q", stateRetired, got)
	}

	if commitments := listActive(t, s, clock.Now()); len(commitments) != 0 {
		t.Fatalf("retired plan must not feed commitments, got %d", len(commitments))
	}
}

// TestQueuedDeletedStaysTerminal verifies queued-deleted is sticky: the clock
// passing Start must NOT resurrect a deleted-queued plan to active.
func TestQueuedDeletedStaysTerminal(t *testing.T) {
	s, clock := newTestStore(t)
	id, err := s.CreateSavingsPlan(t.Context(), &driver.CreateInput{
		OfferingID:   storeTestOffering,
		Commitment:   "0.500",
		PurchaseTime: clock.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if err := s.DeleteQueuedSavingsPlan(t.Context(), id); err != nil {
		t.Fatalf("deleteQueued: %v", err)
	}

	if got := stateOf(t, s); got != stateQueuedDeleted {
		t.Fatalf("after delete: expected %q, got %q", stateQueuedDeleted, got)
	}

	// Advancing past what would have been Start must not revive it.
	clock.Advance(2 * time.Hour)

	if got := stateOf(t, s); got != stateQueuedDeleted {
		t.Fatalf("after advance: expected sticky %q, got %q", stateQueuedDeleted, got)
	}

	if commitments := listActive(t, s, clock.Now()); len(commitments) != 0 {
		t.Fatalf("queued-deleted plan must never feed commitments, got %d", len(commitments))
	}

	// Deleting an already-deleted (non-queued) plan must fail.
	if err := s.DeleteQueuedSavingsPlan(t.Context(), id); err == nil {
		t.Fatal("expected error deleting a queued-deleted plan")
	}
}

// TestDeleteRejectsActive verifies a plan whose Start has passed (now active)
// cannot be deleted through the queued path, using the effective state.
func TestDeleteRejectsActive(t *testing.T) {
	s, clock := newTestStore(t)

	id, err := s.CreateSavingsPlan(t.Context(), &driver.CreateInput{
		OfferingID:   storeTestOffering,
		Commitment:   "1.000",
		PurchaseTime: clock.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	clock.Advance(2 * time.Hour) // plan is now active

	if err := s.DeleteQueuedSavingsPlan(t.Context(), id); err == nil {
		t.Fatal("expected error deleting an active plan via the queued path")
	}
}

func listActive(t *testing.T, s *Mock, at time.Time) []cost.Commitment {
	t.Helper()

	out, err := s.ListActive(context.Background(), at)
	if err != nil {
		t.Fatalf("ListActive: %v", err)
	}

	return out
}

// TestListReportCommitments covers the plans a Cost Explorer report over a
// past window sees, and the windows Cost Explorer refuses.
func TestListReportCommitments(t *testing.T) {
	ctx := t.Context()
	s, clock := newTestStore(t)
	bought := clock.Now()

	id, err := s.CreateSavingsPlan(ctx, &driver.CreateInput{OfferingID: storeTestOffering, Commitment: "2"})
	if err != nil {
		t.Fatalf("CreateSavingsPlan: %v", err)
	}

	queued, err := s.CreateSavingsPlan(ctx, &driver.CreateInput{
		OfferingID: storeTestOffering, Commitment: "1", PurchaseTime: bought.Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateSavingsPlan queued: %v", err)
	}

	if err := s.DeleteQueuedSavingsPlan(ctx, queued); err != nil {
		t.Fatalf("DeleteQueuedSavingsPlan: %v", err)
	}

	clock.Advance(10 * dayDuration)

	windows := []struct {
		name       string
		start, end time.Time
		want       int
	}{
		{"plan starts inside", bought.Add(-dayDuration), bought.Add(dayDuration), 1},
		{"plan covers all of it", bought.Add(dayDuration), bought.Add(2 * dayDuration), 1},
		{"ends when the plan starts", bought.Add(-dayDuration), bought, 0},
	}
	for _, w := range windows {
		got, err := s.ListReportCommitments(ctx, w.start, w.end)
		if err != nil {
			t.Fatalf("%s: %v", w.name, err)
		}

		if len(got) != w.want || (w.want == 1 && got[0].ID != id) {
			t.Fatalf("%s: commitments = %+v, want %d of plan %s", w.name, got, w.want, id)
		}
	}

	now := clock.Now()

	refused := map[string][2]time.Time{
		"empty":            {now.Add(-dayDuration), now.Add(-dayDuration)},
		"in the future":    {now.Add(-dayDuration), now.Add(dayDuration)},
		"before retention": {now.AddDate(0, -reportRetentionMonths, -1), now.Add(-dayDuration)},
	}
	for name, w := range refused {
		if _, err := s.ListReportCommitments(ctx, w[0], w[1]); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("%s window: err = %v, want InvalidArgument", name, err)
		}
	}
}

// TestSavingsPlansRates covers the rates of an offering and of a plan, and
// that a caller cannot change the catalog through them.
func TestSavingsPlansRates(t *testing.T) {
	ctx := t.Context()
	s, _ := newTestStore(t)

	all, err := s.DescribeSavingsPlansOfferingRates(ctx, nil)
	if err != nil || len(all) != len(s.offerings) {
		t.Fatalf("all rates = %d, %v, want one per offering (%d)", len(all), err, len(s.offerings))
	}

	one, err := s.DescribeSavingsPlansOfferingRates(ctx, []string{"sp-offering-ec2-1yr-partial"})
	if err != nil || len(one) != 1 {
		t.Fatalf("rates of one offering = %+v, %v", one, err)
	}

	if p := one[0].Rate.Properties; len(p) != 1 || p[0] != (driver.Property{Name: driver.PropInstanceFamily, Value: "m5"}) {
		t.Fatalf("rate properties = %+v, want the instance family m5", p)
	}

	one[0].Offering.ProductTypes[0] = "changed"

	if off, _ := s.findOffering(one[0].Offering.ID); off.ProductTypes[0] != productEC2 {
		t.Fatal("a returned rate changes the offering catalog")
	}

	if _, err := s.DescribeSavingsPlanRates(ctx, "missing"); !cerrors.IsNotFound(err) {
		t.Fatalf("rates of a missing plan: err = %v, want NotFound", err)
	}
}
