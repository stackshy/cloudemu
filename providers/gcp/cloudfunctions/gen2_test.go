package cloudfunctions

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/cloudrun"
	"github.com/stackshy/cloudemu/v2/providers/gcp/gcs"
	rundrv "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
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

// rejectingEngine refuses one package.
type rejectingEngine struct {
	*fakeEngine
	reject string
}

//nolint:gocritic // fn is the by-value DTO defined by the FunctionEngine contract
func (e *rejectingEngine) Deploy(ctx context.Context, fn config.FunctionDeployment) error {
	if string(fn.Code) == e.reject {
		return cerrors.New(cerrors.InvalidArgument, "bad package")
	}

	return e.fakeEngine.Deploy(ctx, fn)
}

func bucketZip(object string) *driver.Gen2Source {
	return &driver.Gen2Source{StorageSource: &driver.Gen2StorageSource{Bucket: "sources", Object: object}}
}

// TestGen2FailedPatchChangesNothing fails a patch in the engine and in Cloud
// Run: the function, its service and the deployed code stay, and so does a
// staged upload.
func TestGen2FailedPatchChangesNothing(t *testing.T) {
	ctx := t.Context()
	engine := &rejectingEngine{fakeEngine: newFakeEngine(), reject: "bad"}
	opts := config.NewOptions(config.WithFunctionEngine(engine))
	run := cloudrun.New(opts)
	objects := gcs.New(opts)
	m := New(opts)
	m.SetRun(run)
	m.SetObjects(objects)

	requireNoError(t, objects.CreateBucket(ctx, "sources"))
	requireNoError(t, objects.PutObject(ctx, "sources", "good.zip", []byte("good"), "application/zip", nil))
	requireNoError(t, objects.PutObject(ctx, "sources", "bad.zip", []byte("bad"), "application/zip", nil))

	in := gen2Input()
	in.BuildConfig.Source = bucketZip("good.zip")
	created, err := m.CreateGen2Function(ctx, testName, in)
	requireNoError(t, err)

	before, err := run.GetService(ctx, "hello")
	requireNoError(t, err)

	unchanged := func() {
		t.Helper()

		got, getErr := m.GetGen2Function(ctx, testName)
		requireNoError(t, getErr)
		assertEqual(t, created.Revision, got.Revision)
		assertEqual(t, "good.zip", got.BuildConfig.Source.StorageSource.Object)

		svc, getErr := run.GetService(ctx, "hello")
		requireNoError(t, getErr)
		assertEqual(t, before.Etag, svc.Etag)

		code, getErr := m.FunctionSource(ctx, testName, "")
		requireNoError(t, getErr)
		assertEqual(t, "good", string(code))

		for _, deployed := range engine.deployed {
			assertEqual(t, "good", string(deployed))
		}
	}

	_, err = m.UpdateGen2Function(ctx, testName,
		driver.Gen2Function{BuildConfig: &driver.Gen2BuildConfig{Source: bucketZip("bad.zip")}}, nil)
	assertCode(t, cerrors.InvalidArgument, err)
	unchanged()

	// Somebody else takes the service name.
	requireNoError(t, run.DeleteService(ctx, "hello"))
	before, err = run.CreateService(ctx, rundrv.ServiceConfig{
		Name: "hello", Location: before.Location, Project: before.Project,
		Containers: []rundrv.Container{{Image: "i"}},
	})
	requireNoError(t, err)

	token, err := m.GenerateUploadURL(ctx)
	requireNoError(t, err)
	requireNoError(t, m.PutUpload(ctx, token, []byte("next")))

	_, err = m.UpdateGen2Function(ctx, testName, driver.Gen2Function{BuildConfig: &driver.Gen2BuildConfig{
		Source: &driver.Gen2Source{StorageSource: &driver.Gen2StorageSource{
			Bucket: driver.Gen2UploadBucketPrefix + "p1", Object: token + ".zip",
		}},
	}}, nil)
	assertCode(t, cerrors.AlreadyExists, err)
	unchanged()

	code, err := m.TakeUpload(ctx, token)
	requireNoError(t, err)
	assertEqual(t, "next", string(code))
}

// failingRestoreEngine refuses the package "good" once it is armed, which is
// the rollback of a patch.
type failingRestoreEngine struct {
	*fakeEngine
	armed bool
}

//nolint:gocritic // fn is the by-value DTO defined by the FunctionEngine contract
func (e *failingRestoreEngine) Deploy(ctx context.Context, fn config.FunctionDeployment) error {
	if e.armed && string(fn.Code) == "good" {
		return cerrors.New(cerrors.Internal, "engine is down")
	}

	return e.fakeEngine.Deploy(ctx, fn)
}

func (e *failingRestoreEngine) Remove(ctx context.Context, name string) error {
	delete(e.deployed, name)

	return e.fakeEngine.Remove(ctx, name)
}

// TestGen2FailedRestoreIsReported refuses a patch in Cloud Run and then the
// rollback in the engine: the caller learns it, and the refused package no
// longer runs.
func TestGen2FailedRestoreIsReported(t *testing.T) {
	ctx := t.Context()
	engine := &failingRestoreEngine{fakeEngine: newFakeEngine()}
	opts := config.NewOptions(config.WithFunctionEngine(engine))
	run := cloudrun.New(opts)
	objects := gcs.New(opts)
	m := New(opts)
	m.SetRun(run)
	m.SetObjects(objects)

	requireNoError(t, objects.CreateBucket(ctx, "sources"))
	requireNoError(t, objects.PutObject(ctx, "sources", "good.zip", []byte("good"), "application/zip", nil))
	requireNoError(t, objects.PutObject(ctx, "sources", "next.zip", []byte("next"), "application/zip", nil))

	in := gen2Input()
	in.BuildConfig.Source = bucketZip("good.zip")
	_, err := m.CreateGen2Function(ctx, testName, in)
	requireNoError(t, err)

	takeServiceName(t, run)

	engine.armed = true

	_, err = m.UpdateGen2Function(ctx, testName,
		driver.Gen2Function{BuildConfig: &driver.Gen2BuildConfig{Source: bucketZip("next.zip")}}, nil)
	assertCode(t, cerrors.Internal, err)

	if !strings.Contains(err.Error(), "engine is down") {
		t.Fatalf("error %q does not name the failed restore", err)
	}

	if len(engine.deployed) != 0 {
		t.Fatalf("the engine still runs %q", engine.deployed)
	}
}

// heldEngine stops in the deploy of the package "next" until it is let go.
type heldEngine struct {
	*fakeEngine
	entered, let chan struct{}
}

//nolint:gocritic // fn is the by-value DTO defined by the FunctionEngine contract
func (e *heldEngine) Deploy(ctx context.Context, fn config.FunctionDeployment) error {
	if string(fn.Code) == "next" {
		close(e.entered)
		<-e.let
	}

	return e.fakeEngine.Deploy(ctx, fn)
}

// TestGen2RollbackKeepsLaterUpdate updates a function while a patch that Cloud
// Run will refuse is under way: the rollback must not undo that update.
func TestGen2RollbackKeepsLaterUpdate(t *testing.T) {
	ctx := t.Context()
	engine := &heldEngine{fakeEngine: newFakeEngine(), entered: make(chan struct{}), let: make(chan struct{})}
	opts := config.NewOptions(config.WithFunctionEngine(engine))
	run := cloudrun.New(opts)
	objects := gcs.New(opts)
	m := New(opts)
	m.SetRun(run)
	m.SetObjects(objects)

	requireNoError(t, objects.CreateBucket(ctx, "sources"))
	requireNoError(t, objects.PutObject(ctx, "sources", "good.zip", []byte("good"), "application/zip", nil))
	requireNoError(t, objects.PutObject(ctx, "sources", "next.zip", []byte("next"), "application/zip", nil))

	in := gen2Input()
	in.BuildConfig.Source = bucketZip("good.zip")
	_, err := m.CreateGen2Function(ctx, testName, in)
	requireNoError(t, err)

	takeServiceName(t, run)

	patched, updated := make(chan error, 1), make(chan error, 1)

	go func() {
		_, patchErr := m.UpdateGen2Function(ctx, testName,
			driver.Gen2Function{BuildConfig: &driver.Gen2BuildConfig{Source: bucketZip("next.zip")}}, nil)
		patched <- patchErr
	}()

	<-engine.entered

	go func() {
		_, updateErr := m.UpdateFunction(ctx, testName, driver.FunctionConfig{Timeout: 42})
		updated <- updateErr
	}()

	// An update that does not wait for the patch finishes here.
	select {
	case updateErr := <-updated:
		updated <- updateErr
	case <-time.After(100 * time.Millisecond):
	}

	close(engine.let)

	assertCode(t, cerrors.AlreadyExists, <-patched)
	requireNoError(t, <-updated)

	got, err := m.GetFunction(ctx, testName)
	requireNoError(t, err)
	assertEqual(t, 42, got.Timeout)
}

// takeServiceName gives the service name of the function "hello" to somebody
// else, so that Cloud Run refuses its next deploy.
func takeServiceName(t *testing.T, run *cloudrun.Mock) {
	t.Helper()

	svc, err := run.GetService(t.Context(), "hello")
	requireNoError(t, err)
	requireNoError(t, run.DeleteService(t.Context(), "hello"))

	_, err = run.CreateService(t.Context(), rundrv.ServiceConfig{
		Name: "hello", Location: svc.Location, Project: svc.Project,
		Containers: []rundrv.Container{{Image: "i"}},
	})
	requireNoError(t, err)
}

// TestGen2BothUpdatePoliciesRefused checks the runtime update policy oneof on a
// create and on a patch.
func TestGen2BothUpdatePoliciesRefused(t *testing.T) {
	ctx := t.Context()
	m, _ := withRun(config.RealClock{})
	both := &driver.Gen2BuildConfig{AutomaticUpdatePolicy: true, OnDeployUpdatePolicy: true}

	in := gen2Input()
	in.BuildConfig.AutomaticUpdatePolicy, in.BuildConfig.OnDeployUpdatePolicy = true, true
	_, err := m.CreateGen2Function(ctx, testName, in)
	assertCode(t, cerrors.InvalidArgument, err)

	_, err = m.CreateGen2Function(ctx, testName, gen2Input())
	requireNoError(t, err)

	_, err = m.UpdateGen2Function(ctx, testName, driver.Gen2Function{BuildConfig: both}, nil)
	assertCode(t, cerrors.InvalidArgument, err)

	got, err := m.UpdateGen2Function(ctx, testName, driver.Gen2Function{BuildConfig: both},
		[]string{"buildConfig.onDeployUpdatePolicy"})
	requireNoError(t, err)
	assertEqual(t, true, got.BuildConfig.OnDeployUpdatePolicy)
	assertEqual(t, false, got.BuildConfig.AutomaticUpdatePolicy)
}

// TestGen1BumpSourceFollowsMask checks which source a v1 patch writes, and that
// the archive goes only when a repository replaces it.
func TestGen1BumpSourceFollowsMask(t *testing.T) {
	const archive = "gs://sources/fn.zip"

	repo := func(url string) driver.Gen1Metadata {
		return driver.Gen1Metadata{SourceRepository: &driver.Gen1SourceRepository{URL: url}}
	}

	for name, tc := range map[string]struct {
		patch    driver.Gen1Metadata
		mask     []string
		replaced bool
	}{
		"outside the mask":    {patch: repo("https://r"), mask: []string{"description"}},
		"empty without mask":  {patch: repo("")},
		"url named":           {patch: repo("https://r"), mask: []string{"sourceRepository.url"}, replaced: true},
		"repository unmasked": {patch: repo("https://r"), replaced: true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			m := newEngineMock(newFakeEngine())
			cfg := engineFuncConfig()
			cfg.Name = testName

			_, err := m.CreateFunction(ctx, cfg)
			requireNoError(t, err)
			requireNoError(t, m.PutGen1Metadata(ctx, testName, driver.Gen1Metadata{SourceArchiveURL: archive}))
			requireNoError(t, m.BumpGen1Metadata(ctx, testName, tc.patch, tc.mask))

			meta, err := m.Gen1Metadata(ctx, testName)
			requireNoError(t, err)
			_, sourceErr := m.FunctionSource(ctx, testName, "")

			if tc.replaced {
				assertEqual(t, "", meta.SourceArchiveURL)
				assertCode(t, cerrors.NotFound, sourceErr)

				return
			}

			assertEqual(t, archive, meta.SourceArchiveURL)
			requireNoError(t, sourceErr)
		})
	}
}

func TestDefaultServiceAccount(t *testing.T) {
	m := New(config.NewOptions())
	m.SetProjectNumbers(func(string) string { return "42" })

	for project, number := range map[string]string{"p1": "42", "777": "777"} {
		got, err := m.GetDefaultServiceAccount(t.Context(), project)
		requireNoError(t, err)
		assertEqual(t, "projects/"+project+"/serviceAccounts/"+number+"-compute@developer.gserviceaccount.com", got)
	}
}

// TestGen1ConcurrentPatchesKeepEveryField: a patch of one field does not undo a
// concurrent patch of another.
func TestGen1ConcurrentPatchesKeepEveryField(t *testing.T) {
	ctx := t.Context()
	m := New(config.NewOptions())

	for range 200 {
		requireNoError(t, m.PutGen1Metadata(ctx, testName, driver.Gen1Metadata{}))

		var wg sync.WaitGroup

		for field, patch := range map[string]driver.Gen1Metadata{
			"description": {Description: "d"}, "maxInstances": {MaxInstances: 7}, "vpcConnector": {VPCConnector: "v"},
		} {
			wg.Add(1)

			go func() {
				defer wg.Done()

				if err := m.BumpGen1Metadata(context.Background(), testName, patch, []string{field}); err != nil {
					t.Errorf("bump: %v", err)
				}
			}()
		}

		wg.Wait()

		got, err := m.Gen1Metadata(ctx, testName)
		requireNoError(t, err)

		if got.Description != "d" || got.MaxInstances != 7 || got.VPCConnector != "v" {
			t.Fatalf("a patch was lost: %+v", got)
		}
	}
}

// TestGen1HoldFunction lets one patch of a function run at a time.
func TestGen1HoldFunction(t *testing.T) {
	m := New(config.NewOptions())
	_, release := m.HoldGen1Function(t.Context(), testName)
	held := make(chan struct{})

	go func() {
		_, free := m.HoldGen1Function(context.Background(), testName)
		defer free()

		close(held)
	}()

	select {
	case <-held:
		t.Fatal("a second patch holds the function")
	case <-time.After(50 * time.Millisecond):
	}

	release()
	<-held
}

// TestGen1MetadataTimeout applies the timeout rules to the metadata, and clears
// a fraction when a mask names a timeout the patch does not carry.
func TestGen1MetadataTimeout(t *testing.T) {
	ctx := t.Context()
	m := New(config.NewOptions())

	requireNoError(t, m.PutGen1Metadata(ctx, testName, driver.Gen1Metadata{Timeout: "59.5s"}))

	for _, bad := range []string{"540.5s", "-1s", "soon", "1e2s"} {
		assertCode(t, cerrors.InvalidArgument, m.PutGen1Metadata(ctx, testName, driver.Gen1Metadata{Timeout: bad}))
		assertCode(t, cerrors.InvalidArgument,
			m.BumpGen1Metadata(ctx, testName, driver.Gen1Metadata{Timeout: bad}, []string{"timeout"}))
	}

	got, err := m.Gen1Metadata(ctx, testName)
	requireNoError(t, err)
	assertEqual(t, "59.500s", got.Timeout)
	assertEqual(t, int64(1), got.Version)

	requireNoError(t, m.BumpGen1Metadata(ctx, testName, driver.Gen1Metadata{}, []string{"timeout"}))

	got, err = m.Gen1Metadata(ctx, testName)
	requireNoError(t, err)
	assertEqual(t, "", got.Timeout)
}

// TestGen2PatchKeepsGenerationAndClearsSecrets: a patch keeps every digit of the
// generation, and empty secret lists clear without a mask.
func TestGen2PatchKeepsGenerationAndClearsSecrets(t *testing.T) {
	const generation = int64(9007199254740993)

	ctx := t.Context()
	m := New(config.NewOptions())

	in := gen2Input()
	in.BuildConfig.Source.StorageSource.Generation = generation
	in.ServiceConfig.SecretEnvironmentVariables = []driver.Gen2SecretEnv{{Key: "K", Secret: "s"}}
	in.ServiceConfig.SecretVolumes = []driver.Gen2SecretVolume{{MountPath: "/s", Secret: "s"}}
	_, err := m.CreateGen2Function(ctx, testName, in)
	requireNoError(t, err)

	got, err := m.UpdateGen2Function(ctx, testName, driver.Gen2Function{ServiceConfig: &driver.Gen2ServiceConfig{
		SecretEnvironmentVariables: []driver.Gen2SecretEnv{}, SecretVolumes: []driver.Gen2SecretVolume{},
	}}, nil)
	requireNoError(t, err)
	assertEqual(t, generation, got.BuildConfig.Source.StorageSource.Generation)
	assertEqual(t, 0, len(got.ServiceConfig.SecretEnvironmentVariables))
	assertEqual(t, 0, len(got.ServiceConfig.SecretVolumes))
}

// TestGen2EngineFollowsPatch: new settings deploy the kept package again, and a
// source without code takes the function out of the engine.
func TestGen2EngineFollowsPatch(t *testing.T) {
	ctx := t.Context()
	engine := newFakeEngine()
	opts := config.NewOptions(config.WithFunctionEngine(engine))
	objects := gcs.New(opts)
	m := New(opts)
	m.SetObjects(objects)

	requireNoError(t, objects.CreateBucket(ctx, "sources"))
	requireNoError(t, objects.PutObject(ctx, "sources", "fn.zip", []byte("zip"), "application/zip", nil))

	_, err := m.CreateGen2Function(ctx, testName, gen2Input())
	requireNoError(t, err)
	requireNoError(t, objects.DeleteObject(ctx, "sources", "fn.zip"))
	delete(engine.deployed, testName)

	_, err = m.UpdateGen2Function(ctx, testName,
		driver.Gen2Function{BuildConfig: &driver.Gen2BuildConfig{EntryPoint: "Other"}}, []string{"buildConfig.entryPoint"})
	requireNoError(t, err)
	assertEqual(t, "zip", string(engine.deployed[testName]))

	_, err = m.UpdateGen2Function(ctx, testName, driver.Gen2Function{BuildConfig: &driver.Gen2BuildConfig{
		Source: &driver.Gen2Source{RepoSource: &driver.Gen2RepoSource{RepoName: "r", BranchName: "m"}},
	}}, []string{"buildConfig.source"})
	requireNoError(t, err)

	if !slices.Contains(engine.removed, testName) {
		t.Errorf("the old deployment stayed: removed %v", engine.removed)
	}

	out, err := m.Invoke(ctx, driver.InvokeInput{FunctionName: testName, Payload: []byte(`{"echo":1}`)})
	requireNoError(t, err)
	assertEqual(t, `{"echo":1}`, string(out.Payload))
}

func TestGen2GitURIRefused(t *testing.T) {
	m := New(config.NewOptions())

	in := gen2Input()
	in.BuildConfig.Source = &driver.Gen2Source{GitURI: "https://github.com/o/r"}
	_, err := m.CreateGen2Function(t.Context(), testName, in)
	assertCode(t, cerrors.InvalidArgument, err)
}

// TestGen2UploadBucket: a second upload replaces the bytes held for the token,
// and a bucket of another project takes no upload.
func TestGen2UploadBucket(t *testing.T) {
	ctx := t.Context()
	m := New(config.NewOptions())

	token, _, err := m.GenerateGen2UploadURL(ctx, "p1")
	requireNoError(t, err)
	requireNoError(t, m.PutUpload(ctx, token, []byte("old")))

	objects := gcs.New(config.NewOptions())
	m.SetObjects(objects)
	requireNoError(t, m.PutUpload(ctx, token, []byte("new")))

	if code, takeErr := m.TakeUpload(ctx, token); takeErr == nil {
		t.Errorf("the slot still holds %q", code)
	}

	token, source, err := m.GenerateGen2UploadURL(ctx, "victim")
	requireNoError(t, err)
	requireNoError(t, objects.CreateBucket(scope.WithProject(ctx, "other"), source.Bucket))
	assertCode(t, cerrors.PermissionDenied, m.PutUpload(ctx, token, []byte("zip")))

	if _, err = objects.GetObject(ctx, source.Bucket, source.Object); !cerrors.IsNotFound(err) {
		t.Errorf("object in the other project's bucket: %v, want NotFound", err)
	}
}

// TestPubsubDeliveryStaysInTheProject: a trigger on a topic of one project gets
// no message of the same topic id in another.
func TestPubsubDeliveryStaysInTheProject(t *testing.T) {
	ctx := t.Context()
	m := New(config.NewOptions())
	calls := map[string]int{}

	for _, project := range []string{"p1", "p2"} {
		name := "projects/" + project + "/locations/us-central1/functions/f"
		_, err := m.CreateFunction(ctx, driver.FunctionConfig{Name: name, Runtime: "go126"})
		requireNoError(t, err)
		requireNoError(t, m.PutGen1Metadata(ctx, name, driver.Gen1Metadata{EventTrigger: &driver.Gen1EventTrigger{
			EventType: "google.pubsub.topic.publish", Resource: "projects/" + project + "/topics/t",
		}}))
		m.RegisterHandler(name, func(context.Context, []byte) ([]byte, error) {
			calls[project]++
			return nil, nil
		})
	}

	m.InvokeForTopic(ctx, "p1", "t", []byte(`{}`))
	assertEqual(t, 1, calls["p1"])
	assertEqual(t, 0, calls["p2"])
}

// TestPurgeKeepsOtherProjectsFunction: metadata left without its function does
// not make the purge delete the same id in another project.
func TestPurgeKeepsOtherProjectsFunction(t *testing.T) {
	const other = "projects/p2/locations/us-central1/functions/hello"

	ctx := t.Context()
	m := New(config.NewOptions())

	requireNoError(t, m.PutGen1Metadata(ctx, testName, driver.Gen1Metadata{}))
	_, err := m.CreateFunction(ctx, driver.FunctionConfig{Name: other, Runtime: "go126"})
	requireNoError(t, err)
	requireNoError(t, m.Purge(ctx, scope.Scope{Project: "p1"}))

	_, err = m.GetFunction(ctx, other)
	requireNoError(t, err)
}

// TestGen1StorageTriggerStaysInTheProject: only a function of the bucket's
// project gets its events.
func TestGen1StorageTriggerStaysInTheProject(t *testing.T) {
	ctx := t.Context()
	m := New(config.NewOptions())
	objects := gcs.New(config.NewOptions())
	m.SetObjects(objects)
	requireNoError(t, objects.CreateBucket(scope.WithProject(ctx, "p1"), "bkt"))

	calls := map[string]int{}

	for _, project := range []string{"p1", "p2"} {
		name := "projects/" + project + "/locations/us-central1/functions/f"
		_, err := m.CreateFunction(ctx, driver.FunctionConfig{Name: name, Runtime: "go126"})
		requireNoError(t, err)
		requireNoError(t, m.PutGen1Metadata(ctx, name, driver.Gen1Metadata{EventTrigger: &driver.Gen1EventTrigger{
			EventType: eventObjectFinalize, Resource: "projects/_/buckets/bkt",
		}}))
		m.RegisterHandler(name, func(context.Context, []byte) ([]byte, error) {
			calls[project]++
			return nil, nil
		})
	}

	m.InvokeForObjectEvent(ctx, "bkt", "google.cloud.storage.object.v1.finalized", []byte(`{}`))
	assertEqual(t, 1, calls["p1"])
	assertEqual(t, 0, calls["p2"])
}

// TestDirectWritesWaitForARestore: a delete or create through the portable
// driver does not run while a refused patch puts the engine back.
func TestDirectWritesWaitForARestore(t *testing.T) {
	for name, write := range map[string]func(ctx context.Context, m *Mock) error{
		"delete": func(ctx context.Context, m *Mock) error { return m.DeleteFunction(ctx, testName) },
		"create": func(ctx context.Context, m *Mock) error {
			_, err := m.CreateFunction(ctx, driver.FunctionConfig{Name: testName, Runtime: "go126"})
			if cerrors.IsAlreadyExists(err) {
				return nil
			}

			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			engine := &heldRestoreEngine{fakeEngine: newFakeEngine(), entered: make(chan struct{}), let: make(chan struct{})}
			opts := config.NewOptions(config.WithFunctionEngine(engine))
			run := cloudrun.New(opts)
			objects := gcs.New(opts)
			m := New(opts)
			m.SetRun(run)
			m.SetObjects(objects)

			requireNoError(t, objects.CreateBucket(ctx, "sources"))
			requireNoError(t, objects.PutObject(ctx, "sources", "good.zip", []byte("good"), "application/zip", nil))
			requireNoError(t, objects.PutObject(ctx, "sources", "next.zip", []byte("next"), "application/zip", nil))

			in := gen2Input()
			in.BuildConfig.Source = bucketZip("good.zip")
			_, err := m.CreateGen2Function(ctx, testName, in)
			requireNoError(t, err)
			takeServiceName(t, run)

			engine.armed = true
			patched, written := make(chan error, 1), make(chan error, 1)

			go func() {
				_, patchErr := m.UpdateGen2Function(ctx, testName,
					driver.Gen2Function{BuildConfig: &driver.Gen2BuildConfig{Source: bucketZip("next.zip")}}, nil)
				patched <- patchErr
			}()

			<-engine.entered

			go func() { written <- write(ctx, m) }()

			select {
			case <-written:
				t.Error("the write did not wait for the restore")
				written <- nil
			case <-time.After(100 * time.Millisecond):
			}

			close(engine.let)

			assertCode(t, cerrors.AlreadyExists, <-patched)
			requireNoError(t, <-written)
		})
	}
}

// heldRestoreEngine stops in the deploy that puts "good" back until it is let go.
type heldRestoreEngine struct {
	*fakeEngine
	armed        bool
	entered, let chan struct{}
}

//nolint:gocritic // fn is the by-value DTO defined by the FunctionEngine contract
func (e *heldRestoreEngine) Deploy(ctx context.Context, fn config.FunctionDeployment) error {
	if e.armed && string(fn.Code) == "good" {
		close(e.entered)
		<-e.let
	}

	return e.fakeEngine.Deploy(ctx, fn)
}

// pythonEngine takes python runtimes only and can fail every removal.
type pythonEngine struct {
	*fakeEngine
	stuck bool
}

//nolint:gocritic // fn is the by-value DTO defined by the FunctionEngine contract
func (e *pythonEngine) Deploy(ctx context.Context, fn config.FunctionDeployment) error {
	if !strings.HasPrefix(fn.Runtime, "python") {
		return cerrors.Newf(cerrors.InvalidArgument, "unsupported runtime %s", fn.Runtime)
	}

	return e.fakeEngine.Deploy(ctx, fn)
}

func (e *pythonEngine) Remove(ctx context.Context, name string) error {
	if e.stuck {
		return cerrors.New(cerrors.Internal, "engine is down")
	}

	return e.fakeEngine.Remove(ctx, name)
}

func repoPatch() driver.Gen1Metadata {
	return driver.Gen1Metadata{SourceRepository: &driver.Gen1SourceRepository{URL: "https://r"}}
}

// TestPatchToRepositoryDoesNotRedeployTheArchive changes the source and the
// runtime at once: the old archive must not be deployed with the new runtime.
func TestPatchToRepositoryDoesNotRedeployTheArchive(t *testing.T) {
	t.Run("gen1", func(t *testing.T) {
		ctx := t.Context()
		m := newEngineMock(&pythonEngine{fakeEngine: newFakeEngine()})
		cfg := engineFuncConfig()
		cfg.Name = testName

		_, err := m.CreateFunction(ctx, cfg)
		requireNoError(t, err)

		patch := driver.FunctionConfig{Runtime: "nodejs22"}
		meta := repoPatch()
		mask := []string{"runtime", "sourceRepository"}
		requireNoError(t, m.PrepareGen1Update(ctx, testName, &patch, &meta, mask))
		_, err = m.UpdateFunction(ctx, testName, patch)
		requireNoError(t, err)
		requireNoError(t, m.BumpGen1Metadata(ctx, testName, meta, mask))

		_, err = m.FunctionSource(ctx, testName, "")
		assertCode(t, cerrors.NotFound, err)
	})

	t.Run("gen2", func(t *testing.T) {
		ctx := t.Context()
		opts := config.NewOptions(config.WithFunctionEngine(&pythonEngine{fakeEngine: newFakeEngine()}))
		objects := gcs.New(opts)
		m := New(opts)
		m.SetObjects(objects)
		requireNoError(t, objects.CreateBucket(ctx, "sources"))
		requireNoError(t, objects.PutObject(ctx, "sources", "fn.zip", []byte("zip"), "application/zip", nil))

		in := gen2Input()
		in.BuildConfig.Runtime = "python312"
		_, err := m.CreateGen2Function(ctx, testName, in)
		requireNoError(t, err)

		_, err = m.UpdateGen2Function(ctx, testName, driver.Gen2Function{BuildConfig: &driver.Gen2BuildConfig{
			Runtime: "go126",
			Source:  &driver.Gen2Source{RepoSource: &driver.Gen2RepoSource{RepoName: "r", BranchName: "m"}},
		}}, []string{"buildConfig.runtime", "buildConfig.source"})
		requireNoError(t, err)

		_, err = m.FunctionSource(ctx, testName, "")
		assertCode(t, cerrors.NotFound, err)
	})
}

// TestFailedSourceCleanupKeepsMetadata: a repository source whose archive cannot
// be removed from the engine is refused, and nothing is written.
func TestFailedSourceCleanupKeepsMetadata(t *testing.T) {
	ctx := t.Context()
	engine := &pythonEngine{fakeEngine: newFakeEngine()}
	m := newEngineMock(engine)
	cfg := engineFuncConfig()
	cfg.Name = testName

	_, err := m.CreateFunction(ctx, cfg)
	requireNoError(t, err)

	engine.stuck = true

	assertCode(t, cerrors.Internal, m.BumpGen1Metadata(ctx, testName, repoPatch(), []string{"sourceRepository"}))

	got, err := m.Gen1Metadata(ctx, testName)
	requireNoError(t, err)
	assertEqual(t, int64(1), got.Version)

	if got.SourceRepository != nil {
		t.Errorf("source repository = %+v, want none", got.SourceRepository)
	}
}

// TestGen2FailedCreateCleanup: a create that Cloud Run refuses and the engine
// cannot take back is reported, is not invoked, survives a restore and is
// removed by the next create.
func TestGen2FailedCreateCleanup(t *testing.T) {
	ctx := t.Context()
	engine := &pythonEngine{fakeEngine: newFakeEngine(), stuck: true}
	opts := config.NewOptions(config.WithFunctionEngine(engine))
	run := cloudrun.New(opts)
	objects := gcs.New(opts)
	m := New(opts)
	m.SetRun(run)
	m.SetObjects(objects)
	requireNoError(t, objects.CreateBucket(ctx, "sources"))
	requireNoError(t, objects.PutObject(ctx, "sources", "fn.zip", []byte("zip"), "application/zip", nil))

	_, err := run.CreateService(ctx, rundrv.ServiceConfig{
		Name: "hello", Location: "us-central1", Project: "p1", Containers: []rundrv.Container{{Image: "i"}},
	})
	requireNoError(t, err)

	in := gen2Input()
	in.BuildConfig.Runtime = "python312"

	_, err = m.CreateGen2Function(ctx, testName, in)
	assertCode(t, cerrors.Internal, err)

	_, err = m.Invoke(ctx, driver.InvokeInput{FunctionName: testName})
	assertCode(t, cerrors.FailedPrecondition, err)

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := New(opts)
	requireNoError(t, restored.Restore(ctx, seg))
	_, err = restored.Invoke(ctx, driver.InvokeInput{FunctionName: testName})
	assertCode(t, cerrors.FailedPrecondition, err)

	engine.stuck = false
	requireNoError(t, run.DeleteService(ctx, "hello"))

	_, err = m.CreateGen2Function(ctx, testName, in)
	requireNoError(t, err)
}

// mustWait runs call in a write scope and fails the test unless call parks, that
// is, waits for a hold. The returned channel closes when call returned.
func mustWait(t *testing.T, call func(ctx context.Context)) <-chan struct{} {
	t.Helper()

	gate := snapshot.NewGate(config.RealClock{})
	ctx, exit := gate.EnterContext(t.Context(), "write")
	done := make(chan struct{})

	go func() {
		defer exit()
		defer close(done)

		call(ctx)
	}()

	// A pause ends once no scope runs: the call waits or is over.
	resume, err := gate.Pause(t.Context(), time.Minute)
	requireNoError(t, err)
	defer resume()

	select {
	case <-done:
		t.Fatal("the call did not wait")
	default:
	}

	return done
}

// TestRefusedPatchLeftoverIsRemovedByDelete: a patch that Cloud Run refuses and
// whose deployment the engine cannot take back leaves a leftover, which is not
// invoked, survives a restore and goes with the delete.
func TestRefusedPatchLeftoverIsRemovedByDelete(t *testing.T) {
	ctx := t.Context()
	engine := &pythonEngine{fakeEngine: newFakeEngine()}
	opts := config.NewOptions(config.WithFunctionEngine(engine))
	run := cloudrun.New(opts)
	objects := gcs.New(opts)
	m := New(opts)
	m.SetRun(run)
	m.SetObjects(objects)
	requireNoError(t, objects.CreateBucket(ctx, "sources"))
	requireNoError(t, objects.PutObject(ctx, "sources", "fn.zip", []byte("zip"), "application/zip", nil))

	in := gen2Input()
	in.BuildConfig.Runtime = "python312"
	in.BuildConfig.Source = &driver.Gen2Source{RepoSource: &driver.Gen2RepoSource{RepoName: "r", BranchName: "m"}}
	_, err := m.CreateGen2Function(ctx, testName, in)
	requireNoError(t, err)
	takeServiceName(t, run)

	engine.stuck = true
	_, err = m.UpdateGen2Function(ctx, testName,
		driver.Gen2Function{BuildConfig: &driver.Gen2BuildConfig{Source: bucketZip("fn.zip")}}, nil)
	assertCode(t, cerrors.Internal, err)

	out, err := m.Invoke(ctx, driver.InvokeInput{FunctionName: testName, Payload: []byte("ping")})
	requireNoError(t, err)
	assertEqual(t, "ping", string(out.Payload))
	assertEqual(t, 0, len(engine.invoked))

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := New(opts)
	restored.SetRun(run)
	requireNoError(t, restored.Restore(ctx, seg))

	_, err = restored.DeleteGen2Function(ctx, testName)
	assertCode(t, cerrors.Internal, err)

	engine.stuck = false
	_, err = restored.DeleteGen2Function(ctx, testName)
	requireNoError(t, err)
	assertEqual(t, 1, len(engine.removed))
}

// TestDirectMetadataWritesWaitForAPatch: a metadata write from Go does not land
// between the calls of a REST patch, so a patch that passed its check is stored.
func TestDirectMetadataWritesWaitForAPatch(t *testing.T) {
	for name, write := range map[string]func(ctx context.Context, m *Mock) error{
		"put": func(ctx context.Context, m *Mock) error {
			return m.PutGen1Metadata(ctx, testName, driver.Gen1Metadata{MaxInstances: 2})
		},
		"bump": func(ctx context.Context, m *Mock) error {
			return m.BumpGen1Metadata(ctx, testName, driver.Gen1Metadata{MaxInstances: 2}, []string{"maxInstances"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			m := New(config.NewOptions())
			_, err := m.CreateFunction(ctx, driver.FunctionConfig{Name: testName, Runtime: "go126", Code: []byte("zip")})
			requireNoError(t, err)

			held, release := m.HoldGen1Function(ctx, testName)

			patch, meta := driver.FunctionConfig{}, repoPatch()
			meta.MinInstances = 5
			mask := []string{"minInstances", "sourceRepository"}
			requireNoError(t, m.PrepareGen1Update(held, testName, &patch, &meta, mask))
			_, err = m.UpdateFunction(held, testName, patch)
			requireNoError(t, err)

			var writeErr error

			done := mustWait(t, func(ctx context.Context) { writeErr = write(ctx, m) })

			requireNoError(t, m.BumpGen1Metadata(held, testName, meta, mask))
			release()
			<-done

			// The write came after the patch, so it saw what the patch stored.
			if name == "bump" {
				assertCode(t, cerrors.InvalidArgument, writeErr)
			} else {
				requireNoError(t, writeErr)
			}
		})
	}
}

// TestFunctionSourceWaitsForADirectUpdate: the archive is not read while an
// update from Go is deploying another one.
func TestFunctionSourceWaitsForADirectUpdate(t *testing.T) {
	ctx := t.Context()
	engine := &heldEngine{fakeEngine: newFakeEngine(), entered: make(chan struct{}), let: make(chan struct{})}
	m := newEngineMock(engine)
	cfg := engineFuncConfig()
	cfg.Name = testName

	_, err := m.CreateFunction(ctx, cfg)
	requireNoError(t, err)

	updated := make(chan error, 1)

	go func() {
		_, updateErr := m.UpdateFunction(ctx, testName, driver.FunctionConfig{Code: []byte("next"), Framework: "http"})
		updated <- updateErr
	}()

	<-engine.entered

	var (
		got     []byte
		readErr error
	)

	done := mustWait(t, func(ctx context.Context) { got, readErr = m.FunctionSource(ctx, testName, "1") })

	close(engine.let)
	<-done

	requireNoError(t, readErr)
	assertEqual(t, "next", string(got))
	requireNoError(t, <-updated)
}

// recreatingStore gives the upload bucket to another project just before the
// upload is written.
type recreatingStore struct {
	*gcs.Mock
	recreate func()
}

func (s *recreatingStore) BucketProject(ctx context.Context, name string) (string, error) {
	owner, err := s.Mock.BucketProject(ctx, name)
	s.recreate()

	return owner, err
}

func (s *recreatingStore) PutObjectInProject(
	ctx context.Context, project, bucket, key string, data []byte, contentType string, metadata map[string]string,
) error {
	s.recreate()

	return s.Mock.PutObjectInProject(ctx, project, bucket, key, data, contentType, metadata)
}

// TestUploadToARecreatedBucket: a bucket that another project took after the
// upload found it gets no object.
func TestUploadToARecreatedBucket(t *testing.T) {
	ctx := t.Context()
	objects := gcs.New(config.NewOptions())
	m := New(config.NewOptions())

	token, source, err := m.GenerateGen2UploadURL(ctx, "p1")
	requireNoError(t, err)
	requireNoError(t, objects.CreateBucket(scope.WithProject(ctx, "p1"), source.Bucket))

	m.SetObjects(&recreatingStore{Mock: objects, recreate: func() {
		requireNoError(t, objects.DeleteBucket(ctx, source.Bucket))
		requireNoError(t, objects.CreateBucket(scope.WithProject(ctx, "other"), source.Bucket))
	}})

	assertCode(t, cerrors.PermissionDenied, m.PutUpload(ctx, token, []byte("zip")))

	if _, err = objects.GetObject(ctx, source.Bucket, source.Object); !cerrors.IsNotFound(err) {
		t.Errorf("object in the other project's bucket: %v, want NotFound", err)
	}
}
