package cloudemu

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/metrics"
	"github.com/stackshy/cloudemu/v2/features/ratelimit"
	"github.com/stackshy/cloudemu/v2/features/recorder"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/monitoring"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/storage"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestLibraryFeatures pins what a Go caller of the library sees from each
// cross-cutting feature with today's API: one user-visible effect each. The
// commits that move the features to config.WithInterceptors rewrite the setup
// and keep each assertion.
func TestLibraryFeatures(t *testing.T) {
	rows := []struct {
		name string
		run  func(t *testing.T, ctx context.Context)
	}{
		{"library/recording", libRecording},
		{"library/metrics", libMetrics},
		{"library/rate-limit", libRateLimit},
		{"library/inject", libInject},
		{"library/chaos", libChaos},
		{"library/latency-portable", libLatencyPortable},
		{"library/long-running-method", libLongRunningMethod},
		{"library/every-provider", libEveryProvider},
		{"library/chaos-not-propagated", libChaosNotPropagated},
	}

	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) { r.run(t, t.Context()) })
	}
}

// libRecording is LIB-1: a call through a bucket with a recorder is recorded.
func libRecording(t *testing.T, ctx context.Context) {
	rec := recorder.New()
	b := storage.NewBucket(NewAWS().S3, storage.WithRecorder(rec))

	if err := b.CreateBucket(ctx, "lib-recording"); err != nil {
		t.Fatal(err)
	}

	if n := rec.CallCountFor("storage", "CreateBucket"); n != 1 {
		t.Fatalf("recorded CreateBucket calls = %d, want 1", n)
	}
}

// libMetrics is LIB-2: a call through a bucket with a collector is counted.
func libMetrics(t *testing.T, ctx context.Context) {
	mc := metrics.NewCollector()
	b := storage.NewBucket(NewAWS().S3, storage.WithMetrics(mc))

	if err := b.CreateBucket(ctx, "lib-metrics"); err != nil {
		t.Fatal(err)
	}

	for _, m := range mc.All() {
		if m.Name == "calls_total" && m.Labels["operation"] == "CreateBucket" && m.Value == 1 {
			return
		}
	}

	t.Fatalf("no calls_total of 1 for CreateBucket in %+v", mc.All())
}

// libRateLimit is LIB-3: past the burst, with no time passing, a call is
// Throttled.
func libRateLimit(t *testing.T, ctx context.Context) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	b := storage.NewBucket(NewAWS(config.WithClock(clock)).S3, storage.WithRateLimiter(ratelimit.New(1, 2, clock)))

	for _, name := range []string{"lib-rate-1", "lib-rate-2"} {
		if err := b.CreateBucket(ctx, name); err != nil {
			t.Fatalf("call within the burst: %v", err)
		}
	}

	if err := b.CreateBucket(ctx, "lib-rate-3"); !cerrors.IsThrottled(err) {
		t.Fatalf("call past the burst: %v, want Throttled", err)
	}
}

// libInject is LIB-4: an injected error is what the caller gets.
func libInject(t *testing.T, ctx context.Context) {
	injected := cerrors.New(cerrors.Unavailable, "injected outage")
	inj := inject.NewInjector()
	inj.Set("storage", "CreateBucket", injected, inject.Always{})

	b := storage.NewBucket(NewAWS().S3, storage.WithErrorInjection(inj))

	if err := b.CreateBucket(ctx, "lib-inject"); !errors.Is(err, injected) {
		t.Fatalf("CreateBucket: %v, want the injected error", err)
	}
}

// libChaos is LIB-5: during a storage outage a wrapped bucket returns the
// chaos fault.
func libChaos(t *testing.T, ctx context.Context) {
	engine := chaos.New(config.RealClock{})
	defer engine.Stop()

	engine.Apply(chaos.ServiceOutage("storage", time.Minute))

	b := chaos.WrapBucket(NewAWS().S3, engine)

	if err := b.CreateBucket(ctx, "lib-chaos"); err == nil {
		t.Fatal("CreateBucket during the outage succeeded")
	}
}

// libLatencyPortable is LIB-6: WithLatency on the portable bucket delays each
// call by at least the latency.
func libLatencyPortable(t *testing.T, ctx context.Context) {
	const latency = 50 * time.Millisecond

	b := storage.NewBucket(NewAWS().S3, storage.WithLatency(latency))
	start := time.Now()

	if err := b.CreateBucket(ctx, "lib-latency"); err != nil {
		t.Fatal(err)
	}

	if d := time.Since(start); d < latency {
		t.Fatalf("CreateBucket took %v, want at least %v", d, latency)
	}
}

// libLongRunningMethod is LIB-7: a Cloud SQL insert, which the wire server
// answers as an operation, returns the instance directly to a Go caller.
func libLongRunningMethod(t *testing.T, ctx context.Context) {
	gcp := NewGCP()

	inst, err := gcp.CloudSQL.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "lib-sql", Engine: "POSTGRES_15", InstanceClass: "db-f1-micro",
	})
	if err != nil {
		t.Fatal(err)
	}

	if inst.ID != "lib-sql" {
		t.Fatalf("CreateInstance returned %q", inst.ID)
	}

	got, err := gcp.CloudSQL.DescribeInstances(ctx, []string{"lib-sql"})
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 1 || got[0].ID != "lib-sql" || got[0].State != inst.State {
		t.Fatalf("DescribeInstances = %+v, want lib-sql in %q", got, inst.State)
	}
}

// libEveryProvider is LIB-8: every provider constructor gives a working
// typed API: one create and one read of a bucket each.
func libEveryProvider(t *testing.T, ctx context.Context) {
	buckets := map[string]storagedriver.Bucket{
		"aws":   NewAWS().S3,
		"azure": NewAzure().BlobStorage,
		"gcp":   NewGCP().GCS,
		"oci":   NewOCI().ObjectStorage,
	}

	for name, b := range buckets {
		if err := b.CreateBucket(ctx, "lib-every-"+name); err != nil {
			t.Fatalf("%s CreateBucket: %v", name, err)
		}

		list, err := b.ListBuckets(ctx)
		if err != nil {
			t.Fatalf("%s ListBuckets: %v", name, err)
		}

		if !slices.ContainsFunc(list, func(i storagedriver.BucketInfo) bool { return i.Name == "lib-every-"+name }) {
			t.Fatalf("%s ListBuckets = %+v, missing lib-every-%s", name, list, name)
		}
	}
}

// libChaosNotPropagated is LIB-9: chaos and injection set on CloudWatch only
// do not reach EC2. RunInstances succeeds and its auto-metrics reach
// CloudWatch's store through the provider wiring, while calls through the
// wrapped CloudWatch get the fault.
func libChaosNotPropagated(t *testing.T, ctx context.Context) {
	p := NewAWS()

	engine := chaos.New(config.RealClock{})
	defer engine.Stop()

	engine.Apply(chaos.ServiceOutage("monitoring", time.Minute))

	inj := inject.NewInjector()
	inj.Set("monitoring", "ListMetrics", cerrors.New(cerrors.Unavailable, "injected"), inject.Always{})

	chaotic := chaos.WrapMonitoring(p.CloudWatch, engine)
	injected := monitoring.NewMonitoring(p.CloudWatch, monitoring.WithErrorInjection(inj))

	if _, err := chaotic.ListMetrics(ctx, "AWS/EC2"); err == nil {
		t.Fatal("ListMetrics through the chaos wrapper succeeded during the outage")
	}

	if _, err := injected.ListMetrics(ctx, "AWS/EC2"); err == nil {
		t.Fatal("ListMetrics through the injecting wrapper succeeded")
	}

	if _, err := p.EC2.RunInstances(ctx, computedriver.InstanceConfig{ImageID: "ami-test", InstanceType: "t2.micro"}, 1); err != nil {
		t.Fatalf("RunInstances with faults on CloudWatch only: %v", err)
	}

	names, err := p.CloudWatch.ListMetrics(ctx, "AWS/EC2")
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Contains(names, "CPUUtilization") {
		t.Fatalf("CloudWatch metrics after RunInstances = %v, want the EC2 auto-metrics", names)
	}
}
