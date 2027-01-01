package cloudfunctions

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/cloudrun"
	rundrv "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// testSource is a deploy source; without Cloud Storage its object is not read.
func testSource() *driver.Gen2Source {
	return &driver.Gen2Source{StorageSource: &driver.Gen2StorageSource{Bucket: "sources", Object: "fn.zip"}}
}

func gen2Input() driver.Gen2Function {
	return driver.Gen2Function{
		Labels:      map[string]string{"env": "dev"},
		BuildConfig: &driver.Gen2BuildConfig{Runtime: "go126", EntryPoint: "Hello", Source: testSource()},
		ServiceConfig: &driver.Gen2ServiceConfig{
			AvailableMemory: "512Mi", MaxInstanceCount: 3, EnvironmentVariables: map[string]string{"A": "1"},
		},
	}
}

// withRun returns a mock wired to a Cloud Run of its own.
func withRun(clock config.Clock) (*Mock, *cloudrun.Mock) {
	opts := config.NewOptions(config.WithClock(clock))
	run := cloudrun.New(opts)
	m := New(opts)
	m.SetRun(run)

	return m, run
}

func requireNoError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertEqual[T comparable](t *testing.T, want, got T) {
	t.Helper()

	if want != got {
		t.Errorf("got %v, want %v", got, want)
	}
}

func assertCode(t *testing.T, want cerrors.Code, err error) {
	t.Helper()

	if cerrors.GetCode(err) != want {
		t.Fatalf("err = %v, want code %v", err, want)
	}
}

// TestGen2Outputs checks what the service fills in, and that its times come
// from the clock.
func TestGen2Outputs(t *testing.T) {
	ctx := t.Context()
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	clock := config.NewFakeClock(at)
	m, run := withRun(clock)

	created, err := m.CreateGen2Function(ctx, testName, gen2Input())
	requireNoError(t, err)

	svc, err := run.GetService(ctx, "hello")
	requireNoError(t, err)

	sc := created.ServiceConfig

	for field, got := range map[string][2]string{
		"name":        {created.Name, testName},
		"environment": {created.Environment, "GEN_2"},
		"state":       {created.State, "ACTIVE"},
		"registry":    {created.BuildConfig.DockerRegistry, "ARTIFACT_REGISTRY"},
		"account":     {sc.ServiceAccountEmail, "p1-compute@developer.gserviceaccount.com"},
		"cpu":         {sc.AvailableCPU, "0.333"},
		"ingress":     {sc.IngressSettings, "ALLOW_ALL"},
		"service":     {sc.Service, testParent + "/services/hello"},
		"uri":         {sc.URI, svc.URI},
		"url":         {created.URL, svc.URI},
		"image tag":   {svc.Containers[0].Image, "us-central1-docker.pkg.dev/p1/gcf-artifacts/hello:version_1"},
	} {
		if got[0] != got[1] {
			t.Errorf("%s = %q, want %q", field, got[0], got[1])
		}
	}

	assertEqual(t, at, created.CreateTime)
	assertEqual(t, at, created.UpdateTime)
	assertEqual(t, true, *sc.AllTrafficOnLatestRevision)
	assertEqual(t, 1, sc.MaxInstanceRequestConcurrency)
	assertEqual(t, 60, sc.TimeoutSeconds)

	clock.Advance(time.Hour)

	updated, err := m.UpdateGen2Function(ctx, testName, driver.Gen2Function{Description: "d"}, nil)
	requireNoError(t, err)
	assertEqual(t, at, updated.CreateTime)
	assertEqual(t, at.Add(time.Hour), updated.UpdateTime)
	assertEqual(t, sc.URI, updated.ServiceConfig.URI)

	if updated.ServiceConfig.Revision == sc.Revision || updated.Revision != 2 {
		t.Errorf("revision %q (%d) after %q", updated.ServiceConfig.Revision, updated.Revision, sc.Revision)
	}

	// A caller that changes what it got does not change the function.
	updated.Labels["env"] = "changed"

	got, err := m.GetGen2Function(ctx, testName)
	requireNoError(t, err)
	assertEqual(t, "dev", got.Labels["env"])
}

func TestGen2UpdateMask(t *testing.T) {
	ctx := t.Context()

	for name, tc := range map[string]struct {
		mask  []string
		patch driver.Gen2Function
		check func(fn *driver.Gen2Function) bool
	}{
		"no mask keeps what is unset": {
			nil, driver.Gen2Function{ServiceConfig: &driver.Gen2ServiceConfig{MinInstanceCount: 1}},
			func(fn *driver.Gen2Function) bool {
				return fn.ServiceConfig.MinInstanceCount == 1 && fn.ServiceConfig.MaxInstanceCount == 3 &&
					fn.ServiceConfig.EnvironmentVariables["A"] == "1" && fn.Labels["env"] == "dev" && fn.BuildConfig.EntryPoint == "Hello"
			},
		},
		"a masked field that is unset is cleared": {
			[]string{"labels", "serviceConfig.maxInstanceCount"},
			driver.Gen2Function{Description: "not in the mask", ServiceConfig: &driver.Gen2ServiceConfig{MinInstanceCount: 7}},
			func(fn *driver.Gen2Function) bool {
				return fn.Labels == nil && fn.ServiceConfig.MaxInstanceCount == 0 && fn.ServiceConfig.MinInstanceCount == 0 &&
					fn.Description == "" && fn.ServiceConfig.EnvironmentVariables["A"] == "1"
			},
		},
		"a parent covers its fields": {
			[]string{"buildConfig"},
			driver.Gen2Function{BuildConfig: &driver.Gen2BuildConfig{Runtime: "go126", Source: testSource()}},
			func(fn *driver.Gen2Function) bool {
				return fn.BuildConfig.Runtime == "go126" && fn.BuildConfig.EntryPoint == "hello" && fn.ServiceConfig.MaxInstanceCount == 3
			},
		},
		"a masked field is cleared without its block": {
			[]string{"buildConfig.entryPoint", "serviceConfig.environmentVariables"}, driver.Gen2Function{},
			func(fn *driver.Gen2Function) bool {
				return fn.BuildConfig.EntryPoint == "hello" && fn.ServiceConfig.EnvironmentVariables == nil &&
					fn.BuildConfig.Runtime != "" && fn.ServiceConfig.MaxInstanceCount == 3
			},
		},
		"a new memory size moves the default cpu": {
			[]string{"serviceConfig.availableMemory"},
			driver.Gen2Function{ServiceConfig: &driver.Gen2ServiceConfig{AvailableMemory: "2Gi"}},
			func(fn *driver.Gen2Function) bool { return fn.ServiceConfig.AvailableCPU == "1" },
		},
	} {
		t.Run(name, func(t *testing.T) {
			m, _ := withRun(config.RealClock{})

			_, err := m.CreateGen2Function(ctx, testName, gen2Input())
			requireNoError(t, err)

			fn, err := m.UpdateGen2Function(ctx, testName, tc.patch, tc.mask)
			requireNoError(t, err)

			if !tc.check(fn) {
				t.Errorf("function = %+v, build %+v, service %+v", fn, fn.BuildConfig, fn.ServiceConfig)
			}
		})
	}
}

// TestGen2RejectedUpdateChangesNothing: the function and its service stay as
// they were when the rules or Cloud Run refuse a patch.
func TestGen2RejectedUpdateChangesNothing(t *testing.T) {
	ctx := t.Context()
	m, run := withRun(config.RealClock{})

	before, err := m.CreateGen2Function(ctx, testName, gen2Input())
	requireNoError(t, err)

	_, err = m.UpdateGen2Function(ctx, testName, driver.Gen2Function{BuildConfig: &driver.Gen2BuildConfig{}}, []string{"buildConfig.runtime"})
	assertCode(t, cerrors.InvalidArgument, err)

	// Somebody else's service took the name.
	requireNoError(t, run.DeleteService(ctx, "hello"))

	_, err = run.CreateService(ctx, rundrv.ServiceConfig{
		Name: "hello", Project: "p1", Location: "us-central1", Containers: []rundrv.Container{{Image: "img"}},
	})
	requireNoError(t, err)

	_, err = m.UpdateGen2Function(ctx, testName, driver.Gen2Function{Description: "d"}, nil)
	assertCode(t, cerrors.AlreadyExists, err)

	after, err := m.GetGen2Function(ctx, testName)
	requireNoError(t, err)
	assertEqual(t, before.ServiceConfig.Revision, after.ServiceConfig.Revision)
	assertEqual(t, "", after.Description)

	deleted, err := m.DeleteGen2Function(ctx, testName)
	requireNoError(t, err)
	assertEqual(t, "", deleted.ServiceConfig.Service)

	if _, err = run.GetService(ctx, "hello"); err != nil {
		t.Errorf("the other owner's service is gone: %v", err)
	}
}

func TestGen2Errors(t *testing.T) {
	ctx := t.Context()
	m, _ := withRun(config.RealClock{})

	_, err := m.CreateGen2Function(ctx, "hello", gen2Input())
	assertCode(t, cerrors.InvalidArgument, err)

	_, err = m.CreateGen2Function(ctx, testName, driver.Gen2Function{})
	assertCode(t, cerrors.InvalidArgument, err)

	in := gen2Input()
	in.EventTrigger = &driver.Gen2EventTrigger{}
	_, err = m.CreateGen2Function(ctx, testName, in)
	assertCode(t, cerrors.InvalidArgument, err)

	_, err = m.GetGen2Function(ctx, testName)
	assertCode(t, cerrors.NotFound, err)

	_, err = m.UpdateGen2Function(ctx, testName, driver.Gen2Function{}, nil)
	assertCode(t, cerrors.NotFound, err)

	_, err = m.DeleteGen2Function(ctx, testName)
	assertCode(t, cerrors.NotFound, err)
}

// TestGen2CreateDuplicateIsAtomic: of many creates of one name, one deploys.
// The others fail and leave its function and service alone.
func TestGen2CreateDuplicateIsAtomic(t *testing.T) {
	ctx := t.Context()
	m, run := withRun(config.RealClock{})

	const callers = 20

	errs := make([]error, callers)
	fns := make([]*driver.Gen2Function, callers)

	var wg sync.WaitGroup

	for i := range callers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			fns[i], errs[i] = m.CreateGen2Function(ctx, testName, gen2Input())
		}()
	}

	wg.Wait()

	var won *driver.Gen2Function

	for i, err := range errs {
		switch {
		case err != nil:
			assertCode(t, cerrors.AlreadyExists, err)
		case won != nil:
			t.Fatal("two creates of one name succeeded")
		default:
			won = fns[i]
		}
	}

	if won == nil {
		t.Fatal("no create succeeded")
	}

	got, err := m.GetGen2Function(ctx, testName)
	requireNoError(t, err)
	assertEqual(t, won.ServiceConfig.Revision, got.ServiceConfig.Revision)

	svc, err := run.GetService(ctx, "hello")
	requireNoError(t, err)
	assertEqual(t, int64(1), svc.Generation)

	_, err = m.GetFunction(ctx, "hello")
	requireNoError(t, err)

	all, err := m.ListGen2Functions(ctx)
	requireNoError(t, err)
	assertEqual(t, 1, len(all))
}

// TestGen2ConcurrentUpdatesKeepEveryRevision runs 20 patches of one function
// at once: each cuts a revision of its own and none is lost.
func TestGen2ConcurrentUpdatesKeepEveryRevision(t *testing.T) {
	ctx := t.Context()
	m, run := withRun(config.RealClock{})

	_, err := m.CreateGen2Function(ctx, testName, gen2Input())
	requireNoError(t, err)

	const patches = 20

	revisions := make([]int, patches)

	var wg sync.WaitGroup

	for i := range patches {
		wg.Add(1)

		go func() {
			defer wg.Done()

			fn, err := m.UpdateGen2Function(ctx, testName, driver.Gen2Function{Description: "d"}, nil)
			if err != nil {
				t.Errorf("update: %v", err)
				return
			}

			revisions[i] = fn.Revision
		}()
	}

	wg.Wait()
	slices.Sort(revisions)

	for i, r := range revisions {
		if r != i+2 {
			t.Fatalf("revisions = %v, want 2 to %d", revisions, patches+1)
		}
	}

	svc, err := run.GetService(ctx, "hello")
	requireNoError(t, err)
	assertEqual(t, int64(patches+1), svc.Generation)
}

// TestGen2RevisionAfterRestore: the restored function is equal, and its next
// deploy goes on from the saved revision.
func TestGen2RevisionAfterRestore(t *testing.T) {
	ctx := t.Context()
	src, dst := New(config.NewOptions()), New(config.NewOptions())

	_, err := src.CreateGen2Function(ctx, testName, gen2Input())
	requireNoError(t, err)

	before, err := src.UpdateGen2Function(ctx, testName, driver.Gen2Function{Description: "d"}, nil)
	requireNoError(t, err)

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	requireNoError(t, err)
	requireNoError(t, dst.Restore(ctx, seg))

	after, err := dst.GetGen2Function(ctx, testName)
	requireNoError(t, err)
	assertEqual(t, before.UpdateTime, after.UpdateTime)
	assertEqual(t, before.ServiceConfig.Revision, after.ServiceConfig.Revision)

	next, err := dst.UpdateGen2Function(ctx, testName, driver.Gen2Function{Description: "e"}, nil)
	requireNoError(t, err)
	assertEqual(t, 3, next.Revision)
}

// TestGen2SourceUpload deploys the source of an upload slot once.
func TestGen2SourceUpload(t *testing.T) {
	ctx := t.Context()
	m, _ := withRun(config.RealClock{})

	token, err := m.GenerateUploadURL(ctx)
	requireNoError(t, err)
	requireNoError(t, m.PutUpload(ctx, token, []byte("zip")))

	in := gen2Input()
	in.BuildConfig.Source = &driver.Gen2Source{StorageSource: &driver.Gen2StorageSource{
		Bucket: driver.Gen2UploadBucketPrefix + "p1", Object: token + ".zip",
	}}

	_, err = m.CreateGen2Function(ctx, testName, in)
	requireNoError(t, err)

	_, err = m.TakeUpload(ctx, token)
	assertCode(t, cerrors.InvalidArgument, err)
}

func TestGen1Metadata(t *testing.T) {
	ctx := t.Context()
	m := New(config.NewOptions())

	unknown, err := m.Gen1Metadata(ctx, testName)
	requireNoError(t, err)
	assertEqual(t, int64(1), unknown.Version)
	assertEqual(t, "p1@appspot.gserviceaccount.com", unknown.ServiceAccountEmail)

	requireNoError(t, m.PutGen1Metadata(ctx, testName, driver.Gen1Metadata{
		Description: "first", MaxInstances: 4, SourceUploadURL: "u1",
		EventTrigger: &driver.Gen1EventTrigger{EventType: "google.pubsub.topic.publish", Resource: "projects/p/topics/t"},
	}))

	first, err := m.Gen1Metadata(ctx, testName)
	requireNoError(t, err)
	assertEqual(t, "ALLOW_ALL", first.IngressSettings)
	assertEqual(t, "ARTIFACT_REGISTRY", first.DockerRegistry)

	requireNoError(t, m.BumpGen1Metadata(ctx, testName, driver.Gen1Metadata{SourceUploadURL: "u2"}, []string{"description", "ingressSettings"}))

	second, err := m.Gen1Metadata(ctx, testName)
	requireNoError(t, err)
	assertEqual(t, int64(2), second.Version)
	assertEqual(t, "", second.Description)
	assertEqual(t, "ALLOW_ALL", second.IngressSettings)
	assertEqual(t, 4, second.MaxInstances)
	assertEqual(t, "u2", second.SourceUploadURL)
	assertEqual(t, "google.pubsub.topic.publish", second.EventTrigger.EventType)

	if second.BuildID == first.BuildID {
		t.Error("an update kept the build id")
	}

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	dst := New(config.NewOptions())
	requireNoError(t, dst.Restore(ctx, seg))
	requireNoError(t, dst.BumpGen1Metadata(ctx, testName, driver.Gen1Metadata{}, nil))

	all, err := dst.ListGen1Metadata(ctx)
	requireNoError(t, err)

	if len(all) != 1 || all[0].Version != 3 || all[0].Name != testName {
		t.Errorf("metadata after the restore = %+v", all)
	}

	requireNoError(t, dst.DeleteGen1Metadata(ctx, testName))
	requireNoError(t, dst.DeleteGen1Metadata(ctx, testName))

	all, err = dst.ListGen1Metadata(ctx)
	requireNoError(t, err)
	assertEqual(t, 0, len(all))
}

// TestGen1ConcurrentBumps: no update of a function loses the version of
// another.
func TestGen1ConcurrentBumps(t *testing.T) {
	m := New(config.NewOptions())

	const bumps = 20

	var wg sync.WaitGroup

	for range bumps {
		wg.Add(1)

		go func() {
			defer wg.Done()

			if err := m.BumpGen1Metadata(context.Background(), testName, driver.Gen1Metadata{}, nil); err != nil {
				t.Errorf("bump: %v", err)
			}
		}()
	}

	wg.Wait()

	got, err := m.Gen1Metadata(t.Context(), testName)
	requireNoError(t, err)
	assertEqual(t, int64(bumps+1), got.Version)
}
