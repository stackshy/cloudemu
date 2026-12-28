package persist_test

import (
	"context"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/outbound"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	"github.com/stackshy/cloudemu/v2/seed"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	ecsdriver "github.com/stackshy/cloudemu/v2/services/ecs/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	fndriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// TestGuardRestoreHasNoSideEffects keeps Restore a pure state load: restoring
// resources that are backed by engines, and the golden state of every cloud,
// calls no engine, sends no request and starts no goroutine. serve restores into a provider set
// before it serves anything; an engine call or a goroutine from Restore would
// act on that set while the old one still runs.
func TestGuardRestoreHasNoSideEffects(t *testing.T) {
	t.Run("engine-backed", restoreEngineBackedHasNoSideEffects)
	t.Run("golden", restoreGoldenHasNoSideEffects)
}

func restoreEngineBackedHasNoSideEffects(t *testing.T) {
	ctx := t.Context()
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))

	var srcRec enginetest.Recorder

	objects := srcRec.Storage()

	src := cloudemu.NewAWS(append(srcRec.Options(), config.WithStorageEngine(objects), config.WithClock(clock))...)
	createEngineBackedResources(t, src)

	for _, kind := range []string{"database.Provision", "cache.Provision", "function.Deploy", "compute.Provision", "container.Run", "storage.Put"} {
		if srcRec.Count(kind) == 0 {
			t.Fatalf("setup made no %s call; calls: %v", kind, srcRec.Calls())
		}
	}

	srcServices, err := src.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	ps, err := persisttest.Save(ctx, srcServices, persist.Options{
		IncludeBodies: true,
		LoadStored: func(ctx context.Context, ref memstore.StoredRef) ([]byte, error) {
			obj, err := objects.Get(ctx, config.StorageRef(ref))

			return obj.Data, err
		},
	})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	if err := src.Close(); err != nil {
		t.Fatal(err)
	}

	var dstRec enginetest.Recorder

	dst := cloudemu.NewAWS(append(dstRec.Options(), config.WithClock(clock))...)
	defer dst.Close()

	dstServices, err := dst.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	before := moduleGoroutines()

	if err := persisttest.Load(ctx, dstServices, ps); err != nil {
		t.Fatalf("restore: %v", err)
	}

	if calls := dstRec.Calls(); len(calls) != 0 {
		t.Errorf("Restore called the engines: %v", calls)
	}

	checkNoNewGoroutines(t, before)
}

// recordingClient is an outbound.Client that sends nothing and counts the calls.
type recordingClient struct{ calls atomic.Int64 }

func (c *recordingClient) Do(context.Context, outbound.Request) (outbound.Response, error) {
	c.calls.Add(1)

	return outbound.Response{Status: 200}, nil
}

// setHTTPClients gives c to every service of targets that takes a client:
// API Gateway, EventBridge and SNS.
func setHTTPClients(t *testing.T, targets map[string]persist.Services, c outbound.Client) {
	t.Helper()

	n := 0

	for _, services := range targets {
		for _, svc := range services {
			if s, ok := svc.(interface{ SetHTTPClient(outbound.Client) }); ok {
				s.SetHTTPClient(c)

				n++
			}
		}
	}

	if n < 3 {
		t.Fatalf("%d services take an outbound client, want at least 3", n)
	}
}

// restoreGoldenHasNoSideEffects restores the golden state into fresh AWS,
// Azure, GCP and OCI providers built with recording engines and clients.
func restoreGoldenHasNoSideEffects(t *testing.T) {
	var rec enginetest.Recorder

	snap, clock := goldenSnapshot(t)
	targets := goldenTargets(t, snap, append(rec.Options(), config.WithClock(clock))...)

	var client recordingClient

	setHTTPClients(t, targets, &client)

	before := moduleGoroutines()

	if err := persist.Apply(t.Context(), snap, targets, nil); err != nil {
		t.Fatalf("restore the golden state: %v", err)
	}

	if calls := rec.Calls(); len(calls) != 0 {
		t.Errorf("Restore called the engines: %v", calls)
	}

	if n := client.calls.Load(); n != 0 {
		t.Errorf("Restore sent %d requests", n)
	}

	checkNoNewGoroutines(t, before)
}

func checkNoNewGoroutines(t *testing.T, before map[string]int) {
	t.Helper()

	for key, n := range moduleGoroutines() {
		if n > before[key] {
			t.Errorf("Restore started %d goroutine(s): %s", n-before[key], key)
		}
	}
}

// createEngineBackedResources applies the seed fixtures and creates one
// resource per engine kind: an RDS instance, an ElastiCache cluster, a Lambda
// function with code, EC2 instances, an ECS task and an S3 object.
func createEngineBackedResources(t *testing.T, p *awsprovider.Provider) {
	t.Helper()

	ctx := context.Background()

	data, err := os.ReadFile("../seed/testdata/fixtures.json")
	if err != nil {
		t.Fatal(err)
	}

	fixtures, err := seed.Load(data)
	if err != nil {
		t.Fatal(err)
	}

	target := seed.Target{Storage: p.S3, Database: p.DynamoDB, Secrets: p.SecretsManager, Compute: p.EC2, IAM: p.IAM}
	if err := seed.Apply(ctx, fixtures, target); err != nil {
		t.Fatalf("seed: %v", err)
	}

	must := func(what string, err error) {
		t.Helper()

		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}

	_, err = p.RDS.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "app-db", Engine: "postgres", InstanceClass: "db.t3.micro", AllocatedStorage: 20,
		MasterUsername: "app", MasterUserPassword: "app-secret-pw", DBName: "appdb",
	})
	must("CreateInstance", err)

	_, err = p.ElastiCache.CreateCache(ctx, cachedriver.CacheConfig{Name: "app-cache", Engine: "redis", NodeType: "cache.t3.micro"})
	must("CreateCache", err)

	_, err = p.Lambda.CreateFunction(ctx, fndriver.FunctionConfig{
		Name: "app-fn", Runtime: "python3.12", Handler: "main.handler", Code: []byte("zip-bytes"),
	})
	must("CreateFunction", err)

	_, err = p.EC2.RunInstances(ctx, computedriver.InstanceConfig{ImageID: "ami-12345", InstanceType: "t3.micro"}, 1)
	must("RunInstances", err)

	_, err = p.ECS.RegisterTaskDefinition(ctx, ecsdriver.RegisterTaskDefinitionInput{
		Family:               "web",
		ContainerDefinitions: []ecsdriver.ContainerDefinition{{Name: "app", Image: "busybox:latest"}},
	})
	must("RegisterTaskDefinition", err)

	_, _, err = p.ECS.RunTask(ctx, ecsdriver.RunTaskInput{TaskDefinition: "web", LaunchType: "EXTERNAL", Count: 1})
	must("RunTask", err)

	must("CreateBucket", p.S3.CreateBucket(ctx, "engine-bucket"))
	must("PutObject", p.S3.PutObject(ctx, "engine-bucket", "k", []byte("v"), "text/plain", nil))
}

// moduleGoroutines counts the goroutines that run module code, keyed by their
// stack prefix: the top frame and the frame that created them.
func moduleGoroutines() map[string]int {
	buf := make([]byte, 1<<20)

	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]

			break
		}

		buf = make([]byte, 2*len(buf))
	}

	out := map[string]int{}

	for _, g := range strings.Split(string(buf), "\n\n") {
		if key := goroutineKey(g); key != "" {
			out[key]++
		}
	}

	return out
}

// goroutineKey returns "<top frame> <- <created by>" for a goroutine whose
// stack runs module code, or "".
func goroutineKey(stack string) string {
	if !strings.Contains(stack, "github.com/stackshy/cloudemu/v2/") {
		return ""
	}

	lines := strings.Split(stack, "\n")
	if len(lines) < 2 {
		return ""
	}

	top := frameFunc(lines[1])
	created := ""

	for _, l := range lines {
		if after, ok := strings.CutPrefix(l, "created by "); ok {
			created = frameFunc(after)
		}
	}

	return top + " <- " + created
}

// frameFunc returns the function of a stack frame line: it strips the
// arguments of a frame and the goroutine id of a "created by" line.
func frameFunc(line string) string {
	line, _, _ = strings.Cut(line, " in goroutine")

	if i := strings.LastIndex(line, "("); i > 0 && strings.HasSuffix(line, ")") {
		return line[:i]
	}

	return line
}
