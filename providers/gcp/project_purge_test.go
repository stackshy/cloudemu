package gcp

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	sldriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	sndriver "github.com/stackshy/cloudemu/v2/services/servicenetworking/driver"
)

// purgeHost is a provider with the project proj-1 beside its own project.
type purgeHost struct {
	*Provider
	clock  *config.FakeClock
	number string // of proj-1
}

func newPurgeHost(t *testing.T, opts ...config.Option) *purgeHost {
	t.Helper()

	fc := config.NewFakeClock(time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC))
	p := New(append(opts, config.WithClock(fc), config.WithProjectID("own"))...)

	made, err := p.ResourceManager.CreateProject(t.Context(), &driver.CreateProjectInput{ID: "proj-1"})
	must(t, err)

	return &purgeHost{Provider: p, clock: fc, number: made.Number}
}

// purge deletes proj-1 and lets the time to restore it pass.
func (h *purgeHost) purge(t *testing.T) {
	t.Helper()

	_, err := h.ResourceManager.DeleteProject(t.Context(), "proj-1")
	must(t, err)

	for range 2 { // the second round removes the retired bodies
		h.clock.Advance(31 * 24 * time.Hour)

		for _, s := range h.Tickables() {
			s.Tick(t.Context(), h.clock.Now())
		}
	}
}

// bodyEngine is a storage engine that keeps the bodies in memory.
type bodyEngine struct {
	mu     sync.Mutex
	bodies map[config.StorageRef][]byte
}

func (e *bodyEngine) Put(_ context.Context, o config.StorageObject) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.bodies[config.StorageRef{Namespace: o.Namespace, Bucket: o.Bucket, Key: o.Key, Version: o.Version}] = o.Data

	return nil
}

func (e *bodyEngine) Get(_ context.Context, r config.StorageRef) (config.StorageObject, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	return config.StorageObject{Namespace: r.Namespace, Bucket: r.Bucket, Key: r.Key, Version: r.Version, Data: e.bodies[r]}, nil
}

func (e *bodyEngine) Delete(_ context.Context, r config.StorageRef) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	delete(e.bodies, r)

	return nil
}

func (e *bodyEngine) Copy(_ context.Context, dst, src config.StorageRef) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.bodies[dst] = e.bodies[src]

	return nil
}

func (e *bodyEngine) held() int {
	e.mu.Lock()
	defer e.mu.Unlock()

	return len(e.bodies)
}

// TestPurgeRemovesEngineBodies: a storage engine loses the objects of a purged
// project, also the noncurrent ones, and keeps those of another.
func TestPurgeRemovesEngineBodies(t *testing.T) {
	engine := &bodyEngine{bodies: map[config.StorageRef][]byte{}}
	h := newPurgeHost(t, config.WithStorageEngine(engine))

	for _, project := range []string{"proj-1", "own"} {
		ctx, bucket := scope.WithProject(t.Context(), project), project+"-bucket"

		must(t, h.GCS.CreateBucket(ctx, bucket))
		must(t, h.GCS.SetBucketVersioning(ctx, bucket, true))
		must(t, h.GCS.PutObject(ctx, bucket, "a", []byte("1"), "text/plain", nil))
		must(t, h.GCS.PutObject(ctx, bucket, "a", []byte("2"), "text/plain", nil))
	}

	if got := engine.held(); got != 4 {
		t.Fatalf("the engine holds %d bodies before the purge, want 4", got)
	}

	h.purge(t)

	if got := engine.held(); got != 2 {
		t.Errorf("the engine holds %d bodies after the purge, want the 2 of the other project", got)
	}
}

// TestPurgeKeepsLibraryNames: a table or an alarm of the Go library that is
// named like the project is not the project's.
func TestPurgeKeepsLibraryNames(t *testing.T) {
	h := newPurgeHost(t)
	ctx := t.Context()

	must(t, h.Firestore.CreateTable(ctx, dbdriver.TableConfig{Name: "proj-1", PartitionKey: "id"}))
	must(t, h.CloudMonitoring.CreateAlarm(ctx, mondriver.AlarmConfig{
		Name: "proj-1 cpu high", Namespace: "n", MetricName: "m", ComparisonOperator: "GreaterThanThreshold",
		Threshold: 1, Period: 60, EvaluationPeriods: 1, Stat: "Average",
	}))

	h.purge(t)

	if _, err := h.Firestore.DescribeTable(ctx, "proj-1"); err != nil {
		t.Errorf("table: %v", err)
	}

	if alarms, err := h.CloudMonitoring.DescribeAlarms(ctx, []string{"proj-1 cpu high"}); err != nil || len(alarms) != 1 {
		t.Errorf("alarms = %v, %v", alarms, err)
	}
}

// TestPurgeKeepsFunctionOfOtherProject: a function another project made under
// the short name of a deleted one stays.
func TestPurgeKeepsFunctionOfOtherProject(t *testing.T) {
	h := newPurgeHost(t)
	ctx := t.Context()

	create := func(project string) {
		_, err := h.CloudFunctions.CreateFunction(ctx, sldriver.FunctionConfig{Name: "fn", Runtime: "go126", Handler: "h"})
		must(t, err)
		must(t, h.CloudFunctions.PutGen1Metadata(ctx, "projects/"+project+"/locations/us-central1/functions/fn", sldriver.Gen1Metadata{}))
	}

	create("proj-1")
	must(t, h.CloudFunctions.DeleteFunction(ctx, "fn"))
	create("own")

	h.purge(t)

	if _, err := h.CloudFunctions.GetFunction(ctx, "fn"); err != nil {
		t.Errorf("function of the other project: %v", err)
	}
}

// TestPurgeFindsConnectionByNumber: Terraform names the network of a private
// connection by the project number.
func TestPurgeFindsConnectionByNumber(t *testing.T) {
	h := newPurgeHost(t)

	_, err := h.ServiceNetworking.Connect(t.Context(), sndriver.ConnectionConfig{
		Service: "servicenetworking.googleapis.com", Network: "projects/" + h.number + "/global/networks/default",
	})
	must(t, err)

	h.purge(t)

	left, err := h.ServiceNetworking.ListConnections(t.Context(), sndriver.AllNetworks)
	must(t, err)

	if len(left) != 0 {
		t.Errorf("connections after the purge = %v", left)
	}
}
