// Package lifecycletest checks that a provider's calls into other services run
// after it released its lock.
package lifecycletest

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// timeout is how long a call may take before it counts as deadlocked.
const timeout = 2 * time.Second

// Reentrant is a service another provider calls. Every call it gets calls Back,
// which goes into the calling provider again: a provider that still holds its
// lock then deadlocks.
type Reentrant struct {
	Back  func(ctx context.Context)
	calls atomic.Int32
}

// Called records one call and runs Back.
func (r *Reentrant) Called(ctx context.Context) {
	r.calls.Add(1)
	r.Back(ctx)
}

// Calls is the number of calls so far.
func (r *Reentrant) Calls() int { return int(r.calls.Load()) }

// Monitoring is a monitoring service that calls back.
type Monitoring struct {
	mondriver.Monitoring
	Reentrant
}

// PutMetricData implements the monitoring driver.
func (m *Monitoring) PutMetricData(ctx context.Context, _ []mondriver.MetricDatum) error {
	m.Called(ctx)

	return nil
}

// Subnets is a networking service that calls back and puts every subnet in Zone.
type Subnets struct {
	Reentrant
	Zone string
}

// DescribeSubnets is the subnet lookup of the networking driver.
func (s *Subnets) DescribeSubnets(ctx context.Context, ids []string) ([]netdriver.SubnetInfo, error) {
	s.Called(ctx)

	out := make([]netdriver.SubnetInfo, len(ids))
	for i, id := range ids {
		out[i] = netdriver.SubnetInfo{ID: id, VPCID: "vpc-1", AvailabilityZone: s.Zone}
	}

	return out, nil
}

// Returns runs call in a lifecycle.Boundary, as the factory's API does. It
// fails when call or its effects deadlock, when call fails and when r got no
// call.
func Returns(t *testing.T, r *Reentrant, call func(ctx context.Context) error) {
	t.Helper()

	before := r.Calls()
	result := make(chan error, 1)

	go func() {
		ctx, done := lifecycle.Boundary(context.Background())
		err := call(ctx)

		done()

		result <- err
	}()

	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(timeout):
		t.Fatalf("no answer after %s: the provider calls the other service while it holds its lock", timeout)
	}

	if r.Calls() == before {
		t.Fatal("the other service was not called")
	}
}

// Deferred is Returns for a side effect: it also fails when r is called before
// call returned.
func Deferred(t *testing.T, r *Reentrant, call func(ctx context.Context) error) {
	t.Helper()

	before := r.Calls()

	Returns(t, r, func(ctx context.Context) error {
		err := call(ctx)

		if r.Calls() != before {
			t.Error("the effect ran before the call was over")
		}

		return err
	})
}

// PerCall checks that the code of a user which run executes inside a call, a
// function handler or a workflow task, sees the effects of each service call it
// makes as soon as that call returned. run hands the ctx of the user's code to
// body.
func PerCall(t *testing.T, run func(ctx context.Context, body func(ctx context.Context)) error) {
	t.Helper()

	ctx, done := lifecycle.Boundary(context.Background())
	defer done()

	ran, seen := false, false

	if err := run(ctx, func(ctx context.Context) {
		ran = true

		call, end := lifecycle.Boundary(ctx)
		lifecycle.Defer(call, func(context.Context) { seen = true })

		if seen {
			t.Error("the effect ran before the service call was over")
		}

		end()

		if !seen {
			t.Error("the effect of a service call waits for the end of the user's code")
		}
	}); err != nil {
		t.Fatal(err)
	}

	if !ran {
		t.Fatal("the user's code did not run")
	}
}
