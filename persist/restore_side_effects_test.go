package persist_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/persist"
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
// calls no engine and starts no goroutine. serve restores into a provider set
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

	src := cloudemu.NewAWS(append(srcRec.Options(), config.WithClock(clock))...)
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

	ps, err := persist.Export(ctx, srcServices, persist.Options{IncludeAssets: true})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	raw, err := json.Marshal(ps)
	if err != nil {
		t.Fatal(err)
	}

	var state persist.ProviderState
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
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

	if err := persist.Restore(ctx, dstServices, &state); err != nil {
		t.Fatalf("restore: %v", err)
	}

	if calls := dstRec.Calls(); len(calls) != 0 {
		t.Errorf("Restore called the engines: %v", calls)
	}

	checkNoNewGoroutines(t, before)
}

// restoreGoldenHasNoSideEffects restores the golden state
// (cmd/cloudemu/testdata/state_golden.json) into fresh AWS, Azure, GCP and
// OCI providers built with recording engines, keyed as serve keys them. The
// shared Kubernetes data plane is not a provider and is left out.
func restoreGoldenHasNoSideEffects(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "cmd", "cloudemu", "testdata", "state_golden.json"))
	if err != nil {
		t.Fatal(err)
	}

	snap, err := persist.Decode(b)
	if err != nil {
		t.Fatal(err)
	}

	var rec enginetest.Recorder

	opts := append(rec.Options(), config.WithClock(config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))))

	aws := cloudemu.NewAWS(opts...)
	defer aws.Close()

	azure := cloudemu.NewAzure(opts...)
	defer azure.Close()

	gcp := cloudemu.NewGCP(opts...)
	defer gcp.Close()

	oci := cloudemu.NewOCI(opts...)
	defer oci.Close()

	global, regional, err := snapshot.Discover(aws)
	if err != nil {
		t.Fatal(err)
	}

	targets := map[string]persist.Services{
		"aws":           global,
		"aws@us-east-1": regional,
		"azure":         snapServices(t, azure),
		"gcp":           snapServices(t, gcp),
		"oci":           snapServices(t, oci),
	}

	for key := range snap.Providers {
		if targets[key] == nil {
			t.Fatalf("golden provider %q has no target here: add it", key)
		}
	}

	before := moduleGoroutines()

	if err := persist.RestoreAll(t.Context(), &snap, targets); err != nil {
		t.Fatalf("restore the golden state: %v", err)
	}

	if calls := rec.Calls(); len(calls) != 0 {
		t.Errorf("Restore called the engines: %v", calls)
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
