package chaos_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	sagemakerdriver "github.com/stackshy/cloudemu/v2/services/sagemaker/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// call is one driver call that can fail, as the provider's chain labels it.
func call(service, op string) *config.Call {
	return &config.Call{Op: config.Op{Service: service, Operation: op, CanFail: true}}
}

func fakeClock() *config.FakeClock {
	return config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
}

func TestNewRequiresClock(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("New(nil) returned an engine")
		}
	}()

	chaos.New(nil)
}

// TestOutageReachesProviderCall runs an S3 write on a provider that has the
// engine in its chain: it fails during the storage outage, never reaches the
// provider, and works again after the window.
func TestOutageReachesProviderCall(t *testing.T) {
	ctx := context.Background()
	clock := fakeClock()
	engine := chaos.New(clock)
	cloud := cloudemu.NewAWS(config.WithInterceptors(engine))

	if err := cloud.S3.CreateBucket(ctx, "b"); err != nil {
		t.Fatal(err)
	}

	put := func() error { return cloud.S3.PutObject(ctx, "b", "k", []byte("x"), "text/plain", nil) }

	engine.Apply(chaos.ServiceOutage("storage", time.Minute))

	err := put()
	if !errors.Is(err, chaos.ErrChaosInjected) || cerrors.GetCode(err) != cerrors.Unavailable {
		t.Fatalf("PutObject during the outage = %v, want ErrChaosInjected with code Unavailable", err)
	}

	if err.Error() != "Unavailable: storage: service unavailable (chaos)" {
		t.Errorf("injected error text = %q", err)
	}

	if _, err = cloud.S3.Mock.GetObject(ctx, "b", "k"); !cerrors.IsNotFound(err) {
		t.Errorf("the failed write reached the provider: %v", err)
	}

	if _, err = cloud.DynamoDB.ListTables(ctx); err != nil {
		t.Errorf("another service failed during the storage outage: %v", err)
	}

	rec := engine.Recorded()
	if len(rec) != 1 || rec[0].Cloud != "aws" || rec[0].Service != "storage" || rec[0].Native != "s3" || rec[0].Operation != "PutObject" {
		t.Errorf("recorded = %+v, want one aws storage s3 PutObject", rec)
	}

	clock.Advance(time.Minute)

	if err = put(); err != nil {
		t.Errorf("PutObject after the window: %v", err)
	}
}

// TestOutageReachesEveryService pins the service label of each capability on
// one provider: an outage of that label fails its calls, and an outage of
// another one does not.
func TestOutageReachesEveryService(t *testing.T) {
	ctx := context.Background()
	engine := chaos.New(config.RealClock{})
	opt := config.WithInterceptors(engine)
	aws, azure, gcp, oci := cloudemu.NewAWS(opt), cloudemu.NewAzure(opt), cloudemu.NewGCP(opt), cloudemu.NewOCI(opt)
	all := scope.Scope{}

	for service, run := range map[string]func() error{
		"storage":           func() error { _, err := aws.S3.ListBuckets(ctx); return err },
		"compute":           func() error { _, err := gcp.GCE.DescribeInstances(ctx, nil, nil); return err },
		"database":          func() error { _, err := oci.NoSQL.ListTables(ctx); return err },
		"cache":             func() error { _, err := azure.Cache.ListCaches(ctx, all); return err },
		"dns":               func() error { _, err := gcp.CloudDNS.ListZones(ctx, all); return err },
		"iam":               func() error { _, err := aws.IAM.ListUsers(ctx); return err },
		"containerregistry": func() error { _, err := azure.ACR.ListRepositories(ctx); return err },
		"logging":           func() error { _, err := gcp.CloudLogging.ListLogGroups(ctx, all); return err },
		"eventbus":          func() error { _, err := aws.EventBridge.ListEventBuses(ctx, all); return err },
		"loadbalancer":      func() error { _, err := azure.LB.DescribeLoadBalancers(ctx, nil); return err },
		"messagequeue":      func() error { _, err := aws.SQS.ListQueues(ctx, ""); return err },
		"monitoring":        func() error { _, err := gcp.CloudMonitoring.ListMetrics(ctx, ""); return err },
		"networking":        func() error { _, err := oci.VCN.DescribeVPCs(ctx, nil); return err },
		"notification":      func() error { _, err := aws.SNS.ListTopics(ctx, all); return err },
		"secrets":           func() error { _, err := azure.KeyVault.ListSecrets(ctx); return err },
		"serverless":        func() error { _, err := gcp.CloudFunctions.ListFunctions(ctx); return err },
		"sagemaker":         func() error { _, err := aws.SageMaker.ListModels(ctx, sagemakerdriver.ListOptions{}); return err },
		"vertexai":          func() error { _, err := gcp.VertexAI.ListCustomJobs(ctx, "us-central1"); return err },
		"azureai":           func() error { _, err := azure.AI.ListAccounts(ctx); return err },
		"azuresearch":       func() error { _, err := azure.Search.ListServices(ctx); return err },
	} {
		t.Run(service, func(t *testing.T) {
			other := engine.Apply(chaos.ServiceOutage("another", time.Hour))
			defer other.Stop()

			if err := run(); err != nil {
				t.Fatalf("call during an outage of another service: %v", err)
			}

			outage := engine.Apply(chaos.ServiceOutage(service, time.Hour))
			defer outage.Stop()

			if err := run(); !errors.Is(err, chaos.ErrChaosInjected) {
				t.Fatalf("call during the outage = %v, want ErrChaosInjected", err)
			}
		})
	}
}

// delayClock records each After and what the writer Gate reports while the
// caller waits on it.
type delayClock struct {
	config.Clock
	gate    *snapshot.Gate
	waits   []time.Duration
	writers []int
	block   bool
}

func (c *delayClock) After(d time.Duration) <-chan time.Time {
	c.waits = append(c.waits, d)
	c.writers = append(c.writers, len(c.gate.Writers()))

	if c.block {
		return nil
	}

	return c.Clock.After(d)
}

func newDelayClock() *delayClock {
	fc := fakeClock()

	return &delayClock{Clock: fc, gate: snapshot.NewGate(fc)}
}

// TestChaosDelayParksTheWriter checks a latency spike waits once on the
// engine's clock, with the request's write scope parked for the wait and
// running again when the provider is called.
func TestChaosDelayParksTheWriter(t *testing.T) {
	clock := newDelayClock()
	engine := chaos.New(clock)
	engine.Apply(chaos.LatencySpike("storage", 50*time.Millisecond, time.Hour))

	ctx, exit := clock.gate.EnterContext(context.Background(), "request")
	defer exit()

	called := 0

	err := engine.Intercept(ctx, call("storage", "PutObject"), func(context.Context) error {
		called++

		if n := len(clock.gate.Writers()); n != 1 {
			t.Errorf("running writers in the provider call = %d, want 1", n)
		}

		return nil
	})
	if err != nil || called != 1 {
		t.Fatalf("Intercept = %v after %d provider calls, want nil after 1", err, called)
	}

	if len(clock.waits) != 1 || clock.waits[0] != 50*time.Millisecond || clock.writers[0] != 0 {
		t.Fatalf("waits = %v with %v running writers, want one 50ms wait with 0", clock.waits, clock.writers)
	}
}

func TestChaosDelayStopsWithTheRequest(t *testing.T) {
	clock := newDelayClock()
	clock.block = true
	engine := chaos.New(clock)
	engine.Apply(chaos.LatencySpike("storage", time.Hour, 2*time.Hour))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := engine.Intercept(ctx, call("storage", "PutObject"), func(context.Context) error {
		t.Error("the provider ran after the request was canceled")

		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Intercept = %v, want context.Canceled", err)
	}
}

// TestInterceptSkipsCallsThatCannotFail: a method with no error result has no
// way to report a fault, so its caller must get the provider's answer.
func TestInterceptSkipsCallsThatCannotFail(t *testing.T) {
	engine := chaos.New(fakeClock())
	engine.Apply(chaos.ServiceOutage("storage", time.Hour))

	c := call("storage", "Exists")
	c.CanFail = false

	called := false

	if err := engine.Intercept(context.Background(), c, func(context.Context) error { called = true; return nil }); err != nil || !called {
		t.Fatalf("Intercept = %v, provider called = %v; want nil, true", err, called)
	}

	if rec := engine.Recorded(); len(rec) != 0 {
		t.Errorf("recorded %+v for a call chaos left alone", rec)
	}
}

func TestEngineNilSafe(t *testing.T) {
	var e *chaos.Engine

	if got := e.Check(call("storage", "PutObject")); got.Error != nil || got.Latency != 0 {
		t.Fatalf("nil engine should be a no-op, got %+v", got)
	}

	cloud := cloudemu.NewAWS(config.WithInterceptors(e))
	if err := cloud.S3.CreateBucket(context.Background(), "b"); err != nil {
		t.Fatalf("nil engine in a chain should be a no-op, got %v", err)
	}
}

func TestEngineNoActiveScenariosReturnsZeroEffect(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	if eff := e.Check(call("storage", "Op")); eff.Latency != 0 || eff.Error != nil {
		t.Fatalf("empty engine should produce zero effect, got %+v", eff)
	}
}

func TestEngineMergesMultipleScenarios(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	e.Apply(chaos.LatencySpike("storage", 10*time.Millisecond, time.Hour))
	e.Apply(chaos.LatencySpike("storage", 20*time.Millisecond, time.Hour))

	eff := e.Check(call("storage", "Op"))
	if eff.Latency != 30*time.Millisecond {
		t.Errorf("latencies should sum: got %v want 30ms", eff.Latency)
	}
}

// TestEngineReturnsTheErrorOfTheOldestScenario checks many times, because a
// random order also gets it right now and then.
func TestEngineReturnsTheErrorOfTheOldestScenario(t *testing.T) {
	first, second := errors.New("first"), errors.New("second")

	for range 100 {
		e := chaos.New(fakeClock())
		oldest := e.Apply(chaos.ProbabilisticFailure("storage", "", first, 1, time.Hour))
		e.Apply(chaos.ProbabilisticFailure("storage", "", second, 1, time.Hour))

		if err := e.Check(call("storage", "Op")).Error; !errors.Is(err, first) {
			t.Fatalf("got %v, want the error of the scenario applied first", err)
		}

		oldest.Stop()

		if err := e.Check(call("storage", "Op")).Error; !errors.Is(err, second) {
			t.Fatalf("got %v, want the error of the scenario that is left", err)
		}
	}
}

func TestEngineExpiresScenariosLazily(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	e.Apply(chaos.LatencySpike("storage", time.Millisecond, 5*time.Millisecond))

	if eff := e.Check(call("storage", "Op")); eff.Latency == 0 {
		t.Fatal("scenario should be active immediately")
	}

	time.Sleep(10 * time.Millisecond)

	// The next Check should drop the expired scenario.
	if eff := e.Check(call("storage", "Op")); eff.Latency != 0 {
		t.Errorf("expected scenario to expire, got %+v", eff)
	}
}

func TestActiveStopRemovesScenario(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	a := e.Apply(chaos.ServiceOutage("storage", time.Hour))

	if e.Check(call("storage", "Op")).Error == nil {
		t.Fatal("scenario should be active")
	}

	a.Stop()

	if eff := e.Check(call("storage", "Op")); eff.Error != nil {
		t.Errorf("scenario should be cleared after Stop, got %v", eff.Error)
	}
}

func TestActiveStopOnNilSafe(t *testing.T) {
	var a *chaos.Active

	a.Stop() // should not panic
}

func TestActiveStopIdempotent(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	a := e.Apply(chaos.ServiceOutage("storage", time.Hour))

	a.Stop()
	a.Stop() // second call should be a no-op
}

func TestEngineStopClearsAllScenarios(t *testing.T) {
	e := chaos.New(config.RealClock{})

	e.Apply(chaos.ServiceOutage("storage", time.Hour))
	e.Apply(chaos.LatencySpike("compute", time.Second, time.Hour))

	e.Stop()

	if eff := e.Check(call("storage", "Op")); eff.Error != nil {
		t.Errorf("Stop should clear storage outage, got %v", eff.Error)
	}

	if eff := e.Check(call("compute", "Op")); eff.Latency != 0 {
		t.Errorf("Stop should clear compute latency, got %v", eff.Latency)
	}
}

func TestRecordedCapturesAppliedEffects(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	e.Apply(chaos.ServiceOutage("storage", time.Hour))

	for range 3 {
		_ = e.Check(call("storage", "Op"))
	}

	rec := e.Recorded()
	if len(rec) != 3 {
		t.Fatalf("len=%d want 3", len(rec))
	}

	for _, r := range rec {
		if r.Service != "storage" || r.Operation != "Op" {
			t.Errorf("recorded event wrong: %+v", r)
		}

		if r.Effect.Error == nil {
			t.Errorf("recorded event missing effect error: %+v", r)
		}

		if r.When.IsZero() {
			t.Errorf("recorded event has zero timestamp: %+v", r)
		}
	}
}

func TestRecordedSkipsNoOps(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	// No scenarios applied: the call should produce no recording.
	_ = e.Check(call("storage", "Op"))

	if rec := e.Recorded(); len(rec) != 0 {
		t.Errorf("expected no recordings without active scenario, got %d", len(rec))
	}
}

func TestResetClearsRecorded(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	e.Apply(chaos.ServiceOutage("storage", time.Hour))
	_ = e.Check(call("storage", "Op"))

	e.Reset()

	if rec := e.Recorded(); len(rec) != 0 {
		t.Errorf("Reset should clear recorded events, got %d", len(rec))
	}
}

func TestEngineConcurrentSafe(t *testing.T) {
	e := chaos.New(config.RealClock{})
	defer e.Stop()

	e.Apply(chaos.LatencySpike("storage", time.Microsecond, time.Hour))

	const workers = 50

	var wg sync.WaitGroup

	for range workers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for range 100 {
				_ = e.Check(call("storage", "Op"))
			}
		}()
	}

	wg.Wait()

	if rec := e.Recorded(); len(rec) != workers*100 {
		t.Errorf("recorded=%d want %d", len(rec), workers*100)
	}
}

func TestErrChaosInjectedExported(t *testing.T) {
	if chaos.ErrChaosInjected == nil {
		t.Fatal("ErrChaosInjected should be a non-nil sentinel")
	}

	if chaos.ErrChaosInjected.Error() == "" {
		t.Error("ErrChaosInjected should have a message")
	}
}
