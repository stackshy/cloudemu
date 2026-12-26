package ec2

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

const riTestOffering = "649fd0c8-1yr-std-noupfront"

func newRITestMock(clock config.Clock) *Mock {
	return New(config.NewOptions(config.WithClock(clock), config.WithRegion("us-east-1")))
}

func riTestClock() *config.FakeClock {
	return config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
}

func purchaseRI(t *testing.T, m driver.ReservedInstances, in driver.PurchaseReservedInstancesOfferingInput) string {
	t.Helper()

	in.OfferingID = riTestOffering

	id, err := m.PurchaseReservedInstancesOffering(context.Background(), in)
	requireNoError(t, err)

	return id
}

func riStates(t *testing.T, m *Mock) map[string]string {
	t.Helper()

	list, err := m.DescribeReservedInstances(context.Background())
	requireNoError(t, err)

	out := map[string]string{}
	for i := range list {
		out[list[i].ID] = list[i].State
	}

	return out
}

// TestReservedInstanceSnapshot proves a purchase, a modification (with its
// retired source) and the client-token index survive an EC2 snapshot into a
// fresh mock, and that the timeline there still follows the provider clock.
func TestReservedInstanceSnapshot(t *testing.T) {
	ctx := context.Background()
	clock := riTestClock()
	src := newRITestMock(clock)

	id := purchaseRI(t, src, driver.PurchaseReservedInstancesOfferingInput{InstanceCount: 2})
	queued := purchaseRI(t, src, driver.PurchaseReservedInstancesOfferingInput{PurchaseTime: clock.Now().Add(time.Hour)})

	modify := driver.ModifyReservedInstancesInput{
		ClientToken: "tok", ReservedInstancesIDs: []string{id},
		Targets: []driver.ReservedInstancesConfiguration{{InstanceCount: 2, InstanceType: "t3.large"}},
	}

	modID, err := src.ModifyReservedInstances(ctx, modify)
	requireNoError(t, err)

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	requireNoError(t, err)

	dst := newRITestMock(clock)
	requireNoError(t, dst.Restore(ctx, seg))

	mods, err := dst.DescribeReservedInstancesModifications(ctx, []string{modID}, nil)
	requireNoError(t, err)

	if len(mods) != 1 || len(mods[0].Results) != 1 {
		t.Fatalf("restored modification = %+v", mods)
	}

	target := mods[0].Results[0].ReservedInstancesID

	got := riStates(t, dst)
	assertEqual(t, 3, len(got))
	assertEqual(t, driver.ReservedInstanceStateRetired, got[id])
	assertEqual(t, driver.ReservedInstanceStateActive, got[target])
	assertEqual(t, driver.ReservedInstanceStateQueued, got[queued])

	clock.Advance(2 * time.Hour)
	assertEqual(t, driver.ReservedInstanceStateActive, riStates(t, dst)[queued])

	again, err := dst.ModifyReservedInstances(ctx, modify)
	requireNoError(t, err)
	assertEqual(t, modID, again)
}

// TestReservedInstanceCopies proves callers cannot change stored state and
// that concurrent purchases, modifications, reads and snapshots are safe.
func TestReservedInstanceCopies(t *testing.T) {
	const workers = 8

	ctx := context.Background()
	m := newRITestMock(riTestClock())

	offs, err := m.DescribeReservedInstancesOfferings(ctx)
	requireNoError(t, err)

	offs[1].PricingTiers[0].Price = -1

	offs, err = m.DescribeReservedInstancesOfferings(ctx)
	requireNoError(t, err)

	if offs[1].PricingTiers[0].Price < 0 {
		t.Fatal("stored offering changed through a returned copy")
	}

	var wg sync.WaitGroup

	for range workers {
		wg.Go(func() {
			id, err := m.PurchaseReservedInstancesOffering(ctx, driver.PurchaseReservedInstancesOfferingInput{OfferingID: riTestOffering})
			if err != nil {
				t.Errorf("purchase: %v", err)

				return
			}

			if _, err := m.ModifyReservedInstances(ctx, driver.ModifyReservedInstancesInput{
				ReservedInstancesIDs: []string{id}, Targets: []driver.ReservedInstancesConfiguration{{InstanceCount: 3}},
			}); err != nil {
				t.Errorf("modify: %v", err)
			}
		})
		wg.Go(func() {
			if _, err := m.DescribeReservedInstances(ctx); err != nil {
				t.Errorf("describe: %v", err)
			}

			if _, err := m.DescribeReservedInstancesModifications(ctx, nil, nil); err != nil {
				t.Errorf("describe modifications: %v", err)
			}
		})
		wg.Go(func() {
			if _, err := snapshottest.Take(ctx, m, snapshot.Options{}); err != nil {
				t.Errorf("snapshot: %v", err)
			}
		})
	}

	wg.Wait()

	active, retired := 0, 0

	for _, state := range riStates(t, m) {
		switch state {
		case driver.ReservedInstanceStateActive:
			active++
		case driver.ReservedInstanceStateRetired:
			retired++
		}
	}

	assertEqual(t, workers, active)
	assertEqual(t, workers, retired)

	mods, err := m.DescribeReservedInstancesModifications(ctx, nil, nil)
	requireNoError(t, err)

	mods[0].Results[0].InstanceCount = -1

	mods, err = m.DescribeReservedInstancesModifications(ctx, nil, nil)
	requireNoError(t, err)
	assertEqual(t, int32(3), mods[0].Results[0].InstanceCount)
}

// interceptFunc is an interceptor built from a function.
type interceptFunc func(ctx context.Context, c *config.Call, next func(context.Context) error) error

func (f interceptFunc) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	return f(ctx, c, next)
}

// TestReservedInstanceIsIntercepted proves the capability goes through the
// interceptor chain of the generated API like any other EC2 operation.
func TestReservedInstanceIsIntercepted(t *testing.T) {
	var ops []string

	rejected := errors.New("rejected by the chain")
	chain := intercept.New(config.NewOptions(config.WithInterceptors(interceptFunc(func(ctx context.Context, c *config.Call, next func(context.Context) error) error {
		ops = append(ops, c.Service+"."+c.Operation)

		if c.Operation == "ModifyReservedInstances" {
			return rejected
		}

		return next(ctx)
	}))), "aws")

	var ri driver.ReservedInstances = NewAPI(newRITestMock(riTestClock()), chain, "ec2")

	id := purchaseRI(t, ri, driver.PurchaseReservedInstancesOfferingInput{})

	_, err := ri.ModifyReservedInstances(context.Background(), driver.ModifyReservedInstancesInput{
		ReservedInstancesIDs: []string{id}, Targets: []driver.ReservedInstancesConfiguration{{InstanceCount: 1}},
	})
	if !errors.Is(err, rejected) {
		t.Fatalf("ModifyReservedInstances = %v, want the chain's error", err)
	}

	if want := []string{"compute.PurchaseReservedInstancesOffering", "compute.ModifyReservedInstances"}; !slices.Equal(ops, want) {
		t.Fatalf("intercepted calls = %v, want %v", ops, want)
	}
}
