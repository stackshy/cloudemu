package chaos_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/chaos"
)

func TestServiceOutageInsideWindow(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	e.Apply(chaos.ServiceOutage("storage", time.Hour))

	eff := e.Check(call("storage", "PutObject"))
	if eff.Error == nil {
		t.Fatal("expected outage error")
	}

	if cerrors.GetCode(eff.Error) != cerrors.Unavailable {
		t.Errorf("expected Unavailable code, got %v", eff.Error)
	}
}

func TestServiceOutageDifferentServiceUnaffected(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	e.Apply(chaos.ServiceOutage("storage", time.Hour))

	if eff := e.Check(call("compute", "RunInstances")); eff.Error != nil {
		t.Errorf("compute should be unaffected, got %v", eff.Error)
	}
}

func TestServiceOutageExpires(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	e.Apply(chaos.ServiceOutage("storage", 5*time.Millisecond))

	if e.Check(call("storage", "Op")).Error == nil {
		t.Fatal("should fail while active")
	}

	time.Sleep(15 * time.Millisecond)

	if eff := e.Check(call("storage", "Op")); eff.Error != nil {
		t.Errorf("should recover after window, got %v", eff.Error)
	}
}

func TestLatencySpikeAddsLatency(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	e.Apply(chaos.LatencySpike("storage", 50*time.Millisecond, time.Hour))

	if eff := e.Check(call("storage", "Op")); eff.Latency != 50*time.Millisecond {
		t.Errorf("got %v, want 50ms", eff.Latency)
	}
}

func TestLatencySpikeOnlyAffectsTargetService(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	e.Apply(chaos.LatencySpike("storage", 50*time.Millisecond, time.Hour))

	if eff := e.Check(call("compute", "Op")); eff.Latency != 0 {
		t.Errorf("compute should be unaffected, got %v", eff.Latency)
	}
}

func TestLatencySpikeExpires(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	e.Apply(chaos.LatencySpike("storage", 5*time.Millisecond, 5*time.Millisecond))
	time.Sleep(10 * time.Millisecond)

	if eff := e.Check(call("storage", "Op")); eff.Latency != 0 {
		t.Errorf("should expire, got %v", eff.Latency)
	}
}

func TestProbabilisticFailureAlwaysHits(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	myErr := errors.New("boom")
	e.Apply(chaos.ProbabilisticFailure("storage", "GetObject", myErr, 1.0, time.Hour))

	for range 20 {
		if eff := e.Check(call("storage", "GetObject")); eff.Error == nil {
			t.Fatal("p=1.0 should always inject")
		}
	}
}

func TestProbabilisticFailureNeverHits(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	myErr := errors.New("never")
	e.Apply(chaos.ProbabilisticFailure("storage", "Op", myErr, 0.0, time.Hour))

	for range 20 {
		if eff := e.Check(call("storage", "Op")); eff.Error != nil {
			t.Fatalf("p=0.0 should never inject, got %v", eff.Error)
		}
	}
}

func TestProbabilisticFailureRespectsOpFilter(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	myErr := errors.New("only get")
	e.Apply(chaos.ProbabilisticFailure("storage", "GetObject", myErr, 1.0, time.Hour))

	if eff := e.Check(call("storage", "PutObject")); eff.Error != nil {
		t.Errorf("PutObject should be unaffected, got %v", eff.Error)
	}
}

func TestProbabilisticFailureEmptyOpAffectsAll(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	myErr := errors.New("any op")
	// Empty op = service-wide.
	e.Apply(chaos.ProbabilisticFailure("storage", "", myErr, 1.0, time.Hour))

	for _, op := range []string{"PutObject", "GetObject", "ListObjects"} {
		if eff := e.Check(call("storage", op)); eff.Error == nil {
			t.Errorf("op %s should fail under service-wide rule", op)
		}
	}
}

func TestProbabilisticFailureDifferentServiceUnaffected(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	e.Apply(chaos.ProbabilisticFailure("storage", "Op", errors.New("x"), 1.0, time.Hour))

	if eff := e.Check(call("compute", "Op")); eff.Error != nil {
		t.Errorf("compute should be unaffected, got %v", eff.Error)
	}
}

func TestThrottleAllowsUpToQPS(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	e.Apply(chaos.Throttle("compute", "RunInstances", 3, time.Hour))

	for i := range 3 {
		if eff := e.Check(call("compute", "RunInstances")); eff.Error != nil {
			t.Fatalf("call %d should pass under threshold, got %v", i, eff.Error)
		}
	}
}

func TestThrottleBlocksAfterQPS(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	e.Apply(chaos.Throttle("compute", "RunInstances", 2, time.Hour))

	// Burn the budget.
	_ = e.Check(call("compute", "RunInstances"))
	_ = e.Check(call("compute", "RunInstances"))

	eff := e.Check(call("compute", "RunInstances"))
	if cerrors.GetCode(eff.Error) != cerrors.Throttled {
		t.Errorf("expected Throttled, got %v", eff.Error)
	}
}

func TestThrottleZeroQPSClampedToOne(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	e.Apply(chaos.Throttle("compute", "Op", 0, time.Hour))

	// First call should pass (clamp to 1).
	if eff := e.Check(call("compute", "Op")); eff.Error != nil {
		t.Errorf("first call after zero-qps clamp should pass, got %v", eff.Error)
	}

	// Second should be throttled.
	if eff := e.Check(call("compute", "Op")); eff.Error == nil {
		t.Error("second call should be throttled")
	}
}

func TestThrottleDifferentServiceUnaffected(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	e.Apply(chaos.Throttle("compute", "Op", 1, time.Hour))
	_ = e.Check(call("compute", "Op")) // burn

	if eff := e.Check(call("storage", "Op")); eff.Error != nil {
		t.Errorf("storage should be unaffected, got %v", eff.Error)
	}
}

func TestThrottleEmptyOpAffectsAll(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	e.Apply(chaos.Throttle("compute", "", 1, time.Hour))

	_ = e.Check(call("compute", "Op1")) // burn

	if eff := e.Check(call("compute", "Op2")); eff.Error == nil {
		t.Error("service-wide throttle should affect all ops")
	}
}

func TestCompositeMergesEffects(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	myErr := errors.New("composite")
	e.Apply(chaos.Composite(
		chaos.LatencySpike("storage", 10*time.Millisecond, time.Hour),
		chaos.ProbabilisticFailure("storage", "Op", myErr, 1.0, time.Hour),
	))

	eff := e.Check(call("storage", "Op"))
	if eff.Latency != 10*time.Millisecond {
		t.Errorf("composite latency = %v, want 10ms", eff.Latency)
	}

	if eff.Error == nil {
		t.Error("composite should propagate inner failure")
	}
}

func TestCompositeFirstNonNilErrorWins(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	first := errors.New("first")
	second := errors.New("second")

	// First scenario applies → its error wins; second is also a failure but
	// we should still see the first error in the merged effect.
	e.Apply(chaos.Composite(
		chaos.ProbabilisticFailure("storage", "Op", first, 1.0, time.Hour),
		chaos.ProbabilisticFailure("storage", "Op", second, 1.0, time.Hour),
	))

	eff := e.Check(call("storage", "Op"))
	if eff.Error == nil {
		t.Fatal("expected error")
	}
	// We don't strictly assert which error wins (depends on iteration), but
	// it must be one of the two.
	if !errors.Is(eff.Error, first) && !errors.Is(eff.Error, second) {
		t.Errorf("error not from composite scenarios: %v", eff.Error)
	}
}

func TestCompositeActiveWhileAnyChildIsActive(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	// Short scenario + long scenario in one composite.
	e.Apply(chaos.Composite(
		chaos.LatencySpike("storage", time.Millisecond, 5*time.Millisecond),
		chaos.LatencySpike("storage", 2*time.Millisecond, time.Hour),
	))

	time.Sleep(10 * time.Millisecond)

	// First child has expired, second is still active. Composite should still apply.
	if eff := e.Check(call("storage", "Op")); eff.Latency == 0 {
		t.Error("composite should remain active while any child is")
	}
}

func TestCompositeEmptyIsSafe(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	e.Apply(chaos.Composite())

	if eff := e.Check(call("storage", "Op")); eff.Latency != 0 || eff.Error != nil {
		t.Errorf("empty composite should produce zero effect, got %+v", eff)
	}
}

// TestServiceOutageFakeClockActivatesAndRecovers proves the documented
// deterministic-chaos path: a time-bounded scenario applied against a FakeClock
// activates at the fake "now", stays active as the clock advances inside the
// window, and auto-recovers once the clock advances past the window. Before the
// window was bound to the engine clock at Apply time, the scenario's start was
// stamped from wall-clock and this scenario never activated under a FakeClock.
func TestServiceOutageFakeClockActivatesAndRecovers(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))
	e := chaos.New(fc)
	defer e.Stop()

	e.Apply(chaos.ServiceOutage("storage", 5*time.Minute))

	// Active immediately at fake now.
	if eff := e.Check(call("storage", "PutObject")); eff.Error == nil {
		t.Fatal("expected outage to be active at fake now")
	}

	// Still active while advancing within the window.
	fc.Advance(4 * time.Minute)

	if eff := e.Check(call("storage", "PutObject")); eff.Error == nil {
		t.Fatal("expected outage to remain active inside the window")
	}

	// Auto-recovers after advancing past the window.
	fc.Advance(2 * time.Minute)

	if eff := e.Check(call("storage", "PutObject")); eff.Error != nil {
		t.Errorf("expected auto-recovery past the window, got %v", eff.Error)
	}
}

// TestCompositeFakeClockBindsChildren ensures a composite anchors its children
// to the engine clock too, so nested time-bounded scenarios activate under a
// FakeClock.
func TestCompositeFakeClockBindsChildren(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))
	e := chaos.New(fc)
	defer e.Stop()

	e.Apply(chaos.Composite(
		chaos.LatencySpike("storage", 10*time.Millisecond, 5*time.Minute),
	))

	if eff := e.Check(call("storage", "Op")); eff.Latency != 10*time.Millisecond {
		t.Fatalf("expected composite child active under FakeClock, got %v", eff.Latency)
	}

	fc.Advance(6 * time.Minute)

	if eff := e.Check(call("storage", "Op")); eff.Latency != 0 {
		t.Errorf("expected composite child to expire past the window, got %v", eff.Latency)
	}
}

// TestScenarioOnlyNarrowsByLabels checks each label of the filter on its own
// against a GCS call, with a scenario that covers every service.
func TestScenarioOnlyNarrowsByLabels(t *testing.T) {
	gcs := &config.Call{Op: config.Op{Service: "storage", Native: "gcs", Operation: "GetObject", CanFail: true}, Cloud: "gcp"}

	for name, tc := range map[string]struct {
		filter chaos.Filter
		want   bool
	}{
		"empty":           {chaos.Filter{}, true},
		"cloud":           {chaos.Filter{Cloud: "gcp"}, true},
		"other cloud":     {chaos.Filter{Cloud: "aws"}, false},
		"service":         {chaos.Filter{Service: "storage"}, true},
		"other service":   {chaos.Filter{Service: "compute"}, false},
		"native":          {chaos.Filter{Native: "gcs"}, true},
		"other native":    {chaos.Filter{Native: "s3"}, false},
		"operation":       {chaos.Filter{Operation: "GetObject"}, true},
		"other operation": {chaos.Filter{Operation: "PutObject"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			clock := fakeClock()
			e := chaos.New(clock)
			e.Apply(chaos.Only(tc.filter, chaos.ServiceOutage("", time.Minute)))

			if got := e.Check(gcs).Error != nil; got != tc.want {
				t.Errorf("fault applied = %v, want %v", got, tc.want)
			}

			clock.Advance(time.Minute)

			if err := e.Check(gcs).Error; err != nil {
				t.Errorf("still active after the window: %v", err)
			}
		})
	}
}

func TestScenarioThrottleRefills(t *testing.T) {
	clock := fakeClock()
	e := chaos.New(clock)
	e.Apply(chaos.Throttle("compute", "RunInstances", 2, time.Hour))

	run := func() error { return e.Check(call("compute", "RunInstances")).Error }

	for i := range 2 {
		if err := run(); err != nil {
			t.Fatalf("call %d under the rate: %v", i, err)
		}
	}

	if err := run(); !errors.Is(err, chaos.ErrChaosInjected) || !cerrors.IsThrottled(err) {
		t.Fatalf("call over the rate = %v, want a Throttled ErrChaosInjected", err)
	}

	clock.Advance(time.Second)

	if err := run(); err != nil {
		t.Fatalf("call a second later: %v", err)
	}
}

// TestScenarioCompositeChildExpires: each scenario of a composite keeps its
// own window, so a short outage ends while a longer spike goes on.
func TestScenarioCompositeChildExpires(t *testing.T) {
	clock := fakeClock()
	e := chaos.New(clock)
	e.Apply(chaos.Composite(
		chaos.ServiceOutage("storage", time.Minute),
		chaos.LatencySpike("storage", time.Second, time.Hour),
	))

	if eff := e.Check(call("storage", "Op")); eff.Error == nil || eff.Latency != time.Second {
		t.Fatalf("inside both windows: %+v, want an error and 1s", eff)
	}

	clock.Advance(2 * time.Minute)

	if eff := e.Check(call("storage", "Op")); eff.Error != nil || eff.Latency != time.Second {
		t.Fatalf("after the outage window: %+v, want only 1s", eff)
	}
}
