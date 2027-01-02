package cloudfunctions

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"path"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rundrv "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	rmdriver "github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var _ driver.GCPFunctions = (*Mock)(nil)

const (
	defaultIngress         = "ALLOW_ALL"
	defaultDockerRegistry  = "ARTIFACT_REGISTRY"
	gen2DefaultMemory      = "256M"
	gen2DefaultCPU         = "0.1666"
	gen2DefaultTimeout     = 60
	gen2DefaultConcurrency = 1
	mebibyte               = 1 << 20
	tokenBytes             = 8
	shortTokenLen          = 6
	revisionTokenLen       = 3

	// frameworkHTTP makes an engine serve the code with the functions framework.
	frameworkHTTP = "http"
)

// functionName is a parsed function name.
type functionName struct {
	project, location, function string
}

func parseFunctionID(name string) (functionName, error) {
	parts := strings.Split(name, "/")

	const nameParts = 6 // projects/{p}/locations/{l}/functions/{f}

	if len(parts) != nameParts || parts[0] != projectsSegment || parts[2] != "locations" || parts[4] != "functions" {
		return functionName{}, cerrors.Newf(cerrors.InvalidArgument,
			"function.name: %q is not projects/{project}/locations/{location}/functions/{function}.", name)
	}

	return functionName{project: parts[1], location: parts[3], function: parts[5]}, nil
}

func (id functionName) parent() string { return "projects/" + id.project + "/locations/" + id.location }

func gen2NotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "function %s not found", path.Base(name))
}

// CreateGen2Function implements driver.GCPFunctions. The portable function
// claims the name for both generations before Cloud Run is asked for anything.
//
//cloudemu:operation lro
//nolint:gocritic // hugeParam: the function is a value like every other driver input.
func (m *Mock) CreateGen2Function(ctx context.Context, name string, fn driver.Gen2Function) (*driver.Gen2Function, error) {
	id, err := parseFunctionID(name)
	if err != nil {
		return nil, err
	}

	if err = m.checkNewGen2(id, &fn); err != nil {
		return nil, err
	}

	release := m.deploys.HoldKeys(ctx, id.function)
	defer release()

	if err = m.removeRefused(ctx, name); err != nil {
		return nil, err
	}

	// A taken name is refused before the upload is used up.
	if m.nameTaken(name) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "function %s already exists", id.function)
	}

	fn = fn.Clone()
	fn.Revision = 1

	code, unstage, err := m.gen2Source(ctx, &fn)

	// A refused create leaves the upload for another try.
	deployed := false

	defer func() {
		if !deployed {
			unstage()
		}
	}()

	if err != nil {
		return nil, err
	}

	m.completeGen2(&fn, id, true)

	if _, err = m.createFunction(ctx, gen2Config(name, &fn, code)); err != nil {
		return nil, err
	}

	if err = m.deployRun(ctx, id, &fn); err != nil {
		return nil, m.dropRefused(ctx, name, err)
	}

	m.gen2.Set(name, fn)

	deployed = true
	fn = fn.Clone()

	return &fn, nil
}

// GetGen2Function implements driver.GCPFunctions.
func (m *Mock) GetGen2Function(_ context.Context, name string) (*driver.Gen2Function, error) {
	fn, ok := m.gen2.Get(name)
	if !ok {
		return nil, gen2NotFound(name)
	}

	fn = fn.Clone()

	return &fn, nil
}

// ListGen2Functions implements driver.GCPFunctions.
func (m *Mock) ListGen2Functions(_ context.Context) ([]driver.Gen2Function, error) {
	out := m.gen2.SortedValues()
	for i := range out {
		out[i] = out[i].Clone()
	}

	return out, nil
}

// UpdateGen2Function implements driver.GCPFunctions. It works on a copy, which
// replaces the function once the rules, Cloud Run and the engine accept it.
// Deploys of one function run one after the other, so none loses the revision
// of another.
//
//cloudemu:operation lro
//nolint:gocritic // hugeParam: the function is a value like every other driver input.
func (m *Mock) UpdateGen2Function(
	ctx context.Context, name string, fn driver.Gen2Function, paths []string,
) (*driver.Gen2Function, error) {
	id, err := parseFunctionID(name)
	if err != nil {
		return nil, err
	}

	release := m.deploys.HoldKeys(ctx, id.function)
	defer release()

	stored, ok := m.gen2.Get(name)
	if !ok {
		return nil, gen2NotFound(name)
	}

	cur, patch, mask := stored.Clone(), fn.Clone(), newUpdateMask(paths)

	if err = checkUpdatePolicies(patch.BuildConfig, mask); err != nil {
		return nil, err
	}

	next, err := mergeGen2(&cur, &patch, mask)
	if err != nil {
		return nil, err
	}

	next.Revision = cur.Revision + 1

	if err = m.validateGen2(next); err != nil {
		return nil, err
	}

	code, replaced, unstage, err := m.patchedSource(ctx, &cur, next, &patch, mask)

	// A refused patch leaves the upload for another try.
	deployed := false

	defer func() {
		if !deployed {
			unstage()
		}
	}()

	if err != nil {
		return nil, err
	}

	m.completeGen2(next, id, false)

	// The engine goes first: a Cloud Run revision cannot be taken back, the
	// portable function can. NotFound when it was deleted through the Go library.
	cfg := gen2Config(name, next, code)
	// A new source without code, such as a repository, leaves no archive and
	// nothing in the engine.
	cfg.DropSource = replaced && len(code) == 0

	revert, err := m.redeploy(ctx, name, &cfg)
	if err != nil {
		return nil, err
	}

	if err = m.deployRun(ctx, id, next); err != nil {
		return nil, rolledBack(err, revert())
	}

	deployed = true

	m.gen2.Set(name, *next)
	out := next.Clone()

	return &out, nil
}

// rolledBack is the error of a refused patch. It also says so when the previous
// deployment could not be put back.
func rolledBack(refusal, restore error) error {
	if restore == nil {
		return refusal
	}

	return cerrors.Newf(cerrors.Internal, "%v; the previous deployment could not be restored: %v", refusal, restore)
}

// DeleteGen2Function implements driver.GCPFunctions.
//
//cloudemu:operation lro
func (m *Mock) DeleteGen2Function(ctx context.Context, name string) (*driver.Gen2Function, error) {
	id, err := parseFunctionID(name)
	if err != nil {
		return nil, err
	}

	release := m.deploys.HoldKeys(ctx, id.function)
	defer release()

	stored, ok := m.gen2.Get(name)
	if !ok {
		return nil, gen2NotFound(name)
	}

	fn := stored.Clone()

	ours, err := m.deleteRun(ctx, id)
	if err != nil {
		return nil, err
	}

	if !ours {
		fn.ServiceConfig.Service = ""
	}

	// The portable function may be gone already, through the Go library.
	if err = m.deleteFunction(ctx, name); err != nil && !cerrors.IsNotFound(err) {
		return nil, err
	}

	m.gen2.Delete(name)

	return &fn, nil
}

// checkNewGen2 applies the rules of a v2 create.
func (m *Mock) checkNewGen2(id functionName, fn *driver.Gen2Function) error {
	if err := ValidateFunctionName(id.function); err != nil {
		return err
	}

	if err := m.checkLocation(id.location, EnvironmentGen2); err != nil {
		return err
	}

	if err := m.validateGen2(fn); err != nil {
		return err
	}

	return checkGen2Source(fn)
}

// validateGen2 applies the v2 deploy rules to a function.
func (m *Mock) validateGen2(fn *driver.Gen2Function) error {
	runtime := orEmpty(fn.BuildConfig).Runtime
	if err := m.validateRuntime("function.build_config.runtime", runtime, EnvironmentGen2); err != nil {
		return err
	}

	if err := checkUpdatePolicies(fn.BuildConfig, nil); err != nil {
		return err
	}

	err := checkDeployMaps(fn.Labels, gen2EnvironmentField, orEmpty(fn.ServiceConfig).EnvironmentVariables)
	if err != nil {
		return err
	}

	if fn.EventTrigger != nil {
		return ValidateGen2EventTrigger(fn.EventTrigger)
	}

	return nil
}

// checkUpdatePolicies refuses a create or patch that writes both runtime update
// policies, which are one oneof.
func checkUpdatePolicies(bc *driver.Gen2BuildConfig, mask updateMask) error {
	config := orEmpty(bc)
	if !config.AutomaticUpdatePolicy || !config.OnDeployUpdatePolicy ||
		!mask.covers("buildConfig.automaticUpdatePolicy") || !mask.covers("buildConfig.onDeployUpdatePolicy") {
		return nil
	}

	return checkSource("function.build_config", "runtime_update_policy", nil,
		[]string{"automatic_update_policy", "on_deploy_update_policy"})
}

// checkGen2Source applies the source oneof of a deploy.
func checkGen2Source(fn *driver.Gen2Function) error {
	var set []string

	source := orEmpty(orEmpty(fn.BuildConfig).Source)
	if source.StorageSource != nil {
		set = append(set, fieldStorageSource)
	}

	if source.RepoSource != nil {
		set = append(set, fieldRepoSource)
	}

	// The v2 API takes gitUri for 1st gen functions only.
	if source.GitURI != "" {
		return cerrors.New(cerrors.InvalidArgument,
			"function.build_config.source.git_uri: this source is valid only for 1st gen functions.")
	}

	return checkSource("function.build_config.source", "source",
		[]string{fieldStorageSource, fieldRepoSource}, set)
}

// patchedSource reads the code of a patch that writes the source, and reports
// whether the source is another one than before. A new source follows the rules
// of a create. The one the function already has may be gone from its bucket: the
// function then keeps the code it was deployed with.
func (m *Mock) patchedSource(
	ctx context.Context, cur, next, patch *driver.Gen2Function, mask updateMask,
) (code []byte, changed bool, unstage func(), err error) {
	unstage = func() {}

	named := orEmpty(patch.BuildConfig).Source != nil
	if mask.explicit() {
		named = mask.covers(fieldBuildSource) || mask.reachesInto(fieldBuildSource)
	}

	if !named {
		return nil, false, unstage, nil
	}

	changed = !reflect.DeepEqual(orEmpty(cur.BuildConfig).Source, orEmpty(next.BuildConfig).Source)
	if changed {
		if srcErr := checkGen2Source(next); srcErr != nil {
			return nil, false, unstage, srcErr
		}
	}

	code, unstage, err = m.gen2Source(ctx, next)
	if err != nil && (changed || !cerrors.IsNotFound(err)) {
		return nil, false, unstage, err
	}

	return code, changed, unstage, nil
}

// gen2Config is the portable function behind fn, which runs when fn is
// invoked. Memory stays unset: it has no exact value in the portable unit.
func gen2Config(name string, fn *driver.Gen2Function, code []byte) driver.FunctionConfig {
	cfg := driver.FunctionConfig{
		Name: name, Runtime: fn.BuildConfig.Runtime, Handler: fn.BuildConfig.EntryPoint,
		Timeout:     fn.ServiceConfig.TimeoutSeconds,
		Environment: mergeGen2Env(fn.BuildConfig.EnvironmentVariables, fn.ServiceConfig.EnvironmentVariables),
	}

	if len(code) > 0 {
		cfg.Code = code
		cfg.Framework = frameworkHTTP
	}

	return cfg
}

// mergeGen2Env puts the runtime environment over the build environment. It is
// never nil: it always describes the whole function, so with both empty an
// update has to clear the stored environment, which a nil map would keep.
func mergeGen2Env(build, service map[string]string) map[string]string {
	out := make(map[string]string, len(build)+len(service))
	for k, v := range build {
		out[k] = v
	}

	for k, v := range service {
		out[k] = v
	}

	return out
}

// gen2Source returns the code of the storage source of fn: the staged upload, or
// the bucket object it names, which must exist. The function keeps these bytes,
// so a later change of the object does not reach it. There is no code for a
// repository, which the emulator does not read, or without Cloud Storage: the
// function then echoes its request. A staged upload is used up; unstage, never
// nil, puts it back for a deploy that fails.
func (m *Mock) gen2Source(ctx context.Context, fn *driver.Gen2Function) (code []byte, unstage func(), err error) {
	unstage = func() {}

	source := orEmpty(orEmpty(fn.BuildConfig).Source).StorageSource
	if source == nil {
		return nil, unstage, nil
	}

	if strings.HasPrefix(source.Bucket, driver.Gen2UploadBucketPrefix) {
		if slot, ok := m.uploads.takeSlot(strings.TrimSuffix(source.Object, ".zip")); ok {
			unstage = func() { m.uploads.put(slot) }

			// The slot of an upload that went to the bucket is empty.
			if slot.code.Len() > 0 {
				return slot.code.Bytes(), unstage, nil
			}
		}
	}

	code, err = m.bucketSource(ctx, source)

	return code, unstage, err
}

// bucketSource reads the object source names, of its generation when it has one.
func (m *Mock) bucketSource(ctx context.Context, source *driver.Gen2StorageSource) ([]byte, error) {
	if m.objects == nil {
		return nil, nil
	}

	var (
		obj *storagedriver.Object
		err error
	)

	if source.Generation == 0 {
		obj, err = m.objects.GetObject(ctx, source.Bucket, source.Object)
	} else {
		store, ok := m.objects.(generationStore)
		if !ok {
			return nil, cerrors.Newf(cerrors.NotFound, "generation %d of object %s not found", source.Generation, source.Object)
		}

		generation := source.Generation
		obj, err = store.GetObjectGCS(ctx, source.Bucket, source.Object, &generation)
	}

	if err != nil {
		return nil, err
	}

	return obj.Data, nil
}

// completeGen2 fills in what the service decides on a deploy: identity, times,
// build, and a default for every setting left out.
func (m *Mock) completeGen2(fn *driver.Gen2Function, id functionName, create bool) {
	fn.Name = id.parent() + "/functions/" + id.function
	fn.Environment = "GEN_2"
	fn.State = stateActive
	fn.UpdateTime = m.opts.Clock.Now().UTC().Truncate(time.Second)

	if create {
		fn.CreateTime = fn.UpdateTime
	}

	if fn.BuildConfig == nil {
		fn.BuildConfig = &driver.Gen2BuildConfig{}
	}

	if fn.ServiceConfig == nil {
		fn.ServiceConfig = &driver.Gen2ServiceConfig{}
	}

	setDefault(&fn.BuildConfig.EntryPoint, id.function)
	setDefault(&fn.BuildConfig.DockerRegistry, defaultDockerRegistry)
	fn.BuildConfig.Build = id.parent() + "/builds/" + randomToken()

	sc := fn.ServiceConfig
	completeServiceConfig(sc, id)
	completeEventTrigger(fn.EventTrigger, id)

	// Without Cloud Run these stand in for what bindRun copies from it. The uri
	// stays the same for the life of the function.
	service := runServiceID(id.function)
	sc.Service = id.parent() + "/services/" + service
	sc.Revision = service + "-000" + strconv.Itoa(fn.Revision) + "-" + randomToken()[:revisionTokenLen]

	if sc.URI == "" || create {
		sc.URI = "https://" + id.function + "-" + randomToken() + "." + id.location + ".run.app"
	}

	fn.URL = sc.URI
}

func completeServiceConfig(sc *driver.Gen2ServiceConfig, id functionName) {
	setDefault(&sc.ServiceAccountEmail, gen2ServiceAccount(id.project))
	setDefault(&sc.AvailableMemory, gen2DefaultMemory)
	setDefault(&sc.AvailableCPU, defaultCPUFor(sc.AvailableMemory))
	setDefault(&sc.TimeoutSeconds, gen2DefaultTimeout)
	setDefault(&sc.IngressSettings, defaultIngress)
	setDefault(&sc.MaxInstanceRequestConcurrency, gen2DefaultConcurrency)

	if sc.AllTrafficOnLatestRevision == nil {
		latest := true
		sc.AllTrafficOnLatestRevision = &latest
	}
}

// completeEventTrigger fills in what Eventarc reports back on a trigger.
func completeEventTrigger(et *driver.Gen2EventTrigger, id functionName) {
	if et == nil {
		return
	}

	setDefault(&et.TriggerRegion, id.location)
	setDefault(&et.ServiceAccountEmail, gen2ServiceAccount(id.project))

	if et.Trigger == "" {
		et.Trigger = "projects/" + id.project + "/locations/" + et.TriggerRegion + "/triggers/" +
			runServiceID(id.function) + "-" + randomToken()[:shortTokenLen]
	}
}

// setDefault gives an unset field its default.
func setDefault[T comparable](field *T, def T) {
	var unset T
	if *field == unset {
		*field = def
	}
}

// defaultCPUFor is the CPU a function gets for its memory size when none is
// set, following the memory and CPU tiers Cloud Functions publishes.
func defaultCPUFor(memory string) string {
	size, ok := memoryBytes(memory)
	if !ok {
		return gen2DefaultCPU
	}

	for _, tier := range []struct {
		upTo float64
		cpu  string
	}{
		{150 * mebibyte, "0.083"},
		{300 * mebibyte, gen2DefaultCPU},
		{600 * mebibyte, "0.333"},
		{1100 * mebibyte, "0.583"},
		{2200 * mebibyte, "1"},
		{8800 * mebibyte, "2"},
		{17600 * mebibyte, "4"},
	} {
		if size <= tier.upTo {
			return tier.cpu
		}
	}

	return "8"
}

// memoryBytes parses a Kubernetes memory quantity such as 256M or 1Gi.
func memoryBytes(v string) (float64, bool) {
	cut := strings.IndexFunc(v, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
	if cut < 0 {
		cut = len(v)
	}

	units := map[string]float64{"": 1, "k": 1e3, "M": 1e6, "G": 1e9, "Ki": 1 << 10, "Mi": mebibyte, "Gi": 1 << 30}
	unit, known := units[v[cut:]]
	n, err := strconv.ParseFloat(v[:cut], 64)

	return n * unit, known && err == nil
}

// GetDefaultServiceAccount implements driver.GCPFunctions. The account is the
// Compute Engine default one, named after the project number. project is an ID
// or already a number.
func (m *Mock) GetDefaultServiceAccount(_ context.Context, project string) (string, error) {
	number := project

	// A project ID starts with a letter.
	if strings.Trim(project, "0123456789") != "" {
		number = ""
		if m.projectNumber != nil {
			number = m.projectNumber(project)
		}

		if number == "" {
			number = rmdriver.DefaultProjectNumber
		}
	}

	return "projects/" + project + "/serviceAccounts/" + number + "-compute@developer.gserviceaccount.com", nil
}

// gen2ServiceAccount is the Compute Engine default service account, which a
// 2nd gen function runs as. The emulator puts the project id where the real
// address has the project number.
func gen2ServiceAccount(project string) string {
	return project + "-compute@developer.gserviceaccount.com"
}

// randomToken is the random part of a generated id.
func randomToken() string {
	b := make([]byte, tokenBytes)
	_, _ = rand.Read(b) // crypto/rand.Read never fails

	return hex.EncodeToString(b)
}

// A 2nd gen function is a Cloud Run service that Cloud Functions builds and
// manages. The service is named after the function and serviceConfig reports
// its name, uri and latest revision.

const (
	maxServiceIDLen      = 63
	scopedServiceHashLen = 4 // bytes

	labelManagedBy   = "goog-managed-by"
	managedByFuncs   = "cloudfunctions"
	runIngressAll    = "INGRESS_TRAFFIC_ALL"
	runIngressVPC    = "INGRESS_TRAFFIC_INTERNAL_ONLY"
	runIngressLB     = "INGRESS_TRAFFIC_INTERNAL_LOAD_BALANCER"
	ingressInternal  = "ALLOW_INTERNAL_ONLY"
	ingressGCLB      = "ALLOW_INTERNAL_AND_GCLB"
	gcfArtifactsRepo = "gcf-artifacts"
)

// ObjectStore is the part of Cloud Storage deploys use: sources are read from
// it, and v2 uploads are written to it.
type ObjectStore interface {
	GetObject(ctx context.Context, bucket, key string) (*storagedriver.Object, error)
	CreateBucket(ctx context.Context, name string) error
	PutObject(ctx context.Context, bucket, key string, data []byte, contentType string, metadata map[string]string) error
	// PutObjectInProject writes only into a bucket the project owns. Uploads use
	// it, so a store without it cannot be wired.
	PutObjectInProject(
		ctx context.Context, project, bucket, key string, data []byte, contentType string, metadata map[string]string,
	) error
}

// generationStore is an ObjectStore that can read one generation of an object.
type generationStore interface {
	GetObjectGCS(ctx context.Context, bucket, key string, generation *int64) (*storagedriver.Object, error)
}

// SetObjects wires the Cloud Storage deploys read their source from.
func (m *Mock) SetObjects(s ObjectStore) { m.objects = s }

// RunServices is the part of Cloud Run a 2nd gen deploy needs.
type RunServices interface {
	CreateService(ctx context.Context, cfg rundrv.ServiceConfig) (*rundrv.Service, error)
	UpdateService(ctx context.Context, cfg rundrv.ServiceConfig) (*rundrv.Service, error)
	GetService(ctx context.Context, name string) (*rundrv.Service, error)
	DeleteService(ctx context.Context, name string) error
}

// SetRun makes the deploys of 2nd gen functions create, update and delete the
// Cloud Run service behind each one.
func (m *Mock) SetRun(r RunServices) { m.run = r }

// runServiceID is the Cloud Run service name of a function: service names are
// lowercase and take no underscores.
func runServiceID(function string) string {
	return strings.ReplaceAll(strings.ToLower(function), "_", "-")
}

// scopedRunServiceID is the service name of a function whose own name is taken in
// another region or project: the name with a hash of the function's resource name.
func scopedRunServiceID(id functionName) string {
	sum := sha256.Sum256([]byte(id.parent() + "/functions/" + id.function))
	suffix := "-" + hex.EncodeToString(sum[:scopedServiceHashLen])
	service := runServiceID(id.function)
	service = service[:min(len(service), maxServiceIDLen-len(suffix))]

	return strings.TrimRight(service, "-") + suffix
}

// backingService is what Cloud Run holds under a function's service name.
type backingService struct {
	id string
	// svc is nil when the name is free.
	svc *rundrv.Service
	// owned reports the service Cloud Functions deployed for this function.
	owned bool
}

// lookupRun finds the service of a function, or the name a new one gets, and
// decides whose it is. Only an owned service is ever updated or deleted.
//
// Real service names are unique per region, but Cloud Run here keys them by name
// alone. When a service of another region or project has the function's name, the
// function gets a name of its own instead.
func (m *Mock) lookupRun(ctx context.Context, id functionName) (backingService, error) {
	scoped := scopedRunServiceID(id)

	svc, err := m.runService(ctx, scoped)
	if err != nil {
		return backingService{}, err
	}

	if svc != nil && ownsRun(id, svc) {
		return backingService{id: scoped, svc: svc, owned: true}, nil
	}

	plain := runServiceID(id.function)

	svc, err = m.runService(ctx, plain)
	if err != nil {
		return backingService{}, err
	}

	if svc != nil && !inRunScope(id, svc) {
		return backingService{id: scoped}, nil
	}

	return backingService{id: plain, svc: svc, owned: svc != nil && ownsRun(id, svc)}, nil
}

// runService returns the service named service, nil when there is none.
func (m *Mock) runService(ctx context.Context, service string) (*rundrv.Service, error) {
	svc, err := m.run.GetService(ctx, service)
	if cerrors.IsNotFound(err) {
		return nil, nil
	}

	return svc, err
}

func inRunScope(id functionName, svc *rundrv.Service) bool {
	return svc.Location == id.location && (svc.Project == "" || svc.Project == id.project)
}

func ownsRun(id functionName, svc *rundrv.Service) bool {
	return inRunScope(id, svc) && svc.Annotations[rundrv.AnnotationFunctionID] == id.function
}

// deployRun creates or redeploys the service of a function and records it on
// fn. A service the function already owns, left over from an earlier deploy, is
// adopted. Another owner's service of the same name in the same region fails
// the deploy untouched. The caller holds the function's deploy key and no lock.
func (m *Mock) deployRun(ctx context.Context, id functionName, fn *driver.Gen2Function) error {
	if m.run == nil {
		return nil
	}

	found, err := m.lookupRun(ctx, id)
	if err != nil {
		return err
	}

	var svc *rundrv.Service

	switch {
	case found.svc == nil:
		svc, err = m.createRun(ctx, id, fn, &found)
	case found.owned:
		// The etag keeps a concurrent replacement of the service safe.
		fn.Revision = max(fn.Revision, int(found.svc.Generation)+1)
		cfg := runConfig(id, fn, found.id)
		cfg.Etag = found.svc.Etag
		svc, err = m.run.UpdateService(ctx, cfg)
	default:
		return runNameTaken(found.id)
	}

	if cerrors.IsAlreadyExists(err) {
		return runNameTaken(found.id)
	}

	if err != nil {
		return err
	}

	bindRun(id, fn, svc)

	return nil
}

// createRun retries once under the scoped name if a concurrent deploy in
// another project or region took the plain name after lookupRun.
func (m *Mock) createRun(
	ctx context.Context, id functionName, fn *driver.Gen2Function, found *backingService,
) (*rundrv.Service, error) {
	svc, err := m.run.CreateService(ctx, runConfig(id, fn, found.id))
	if !cerrors.IsAlreadyExists(err) || found.id != runServiceID(id.function) {
		return svc, err
	}

	other, lookupErr := m.runService(ctx, found.id)
	if lookupErr != nil {
		return nil, lookupErr
	}

	if other == nil || inRunScope(id, other) {
		return nil, err
	}

	found.id = scopedRunServiceID(id)

	return m.run.CreateService(ctx, runConfig(id, fn, found.id))
}

func runNameTaken(service string) error {
	return cerrors.Newf(cerrors.AlreadyExists,
		"Could not create Cloud Run service %s. A Cloud Run service with this name already exists. "+
			"Please redeploy the function with a different name.", service)
}

// deleteRun removes the service of a deleted function. ours is false, and
// nothing is removed, when the name belongs to a service that the function does
// not own.
func (m *Mock) deleteRun(ctx context.Context, id functionName) (ours bool, err error) {
	if m.run == nil {
		return true, nil
	}

	found, err := m.lookupRun(ctx, id)
	if err != nil {
		return false, err
	}

	if found.owned {
		return true, m.run.DeleteService(ctx, found.id)
	}

	return found.svc == nil, nil
}

func bindRun(id functionName, fn *driver.Gen2Function, svc *rundrv.Service) {
	sc := fn.ServiceConfig
	sc.Service = id.parent() + "/services/" + svc.Name
	sc.Revision = path.Base(svc.LatestReadyRevision)
	sc.URI = svc.URI
	fn.URL = svc.URI
}

// runConfig translates a function into the service Cloud Functions deploys for
// it. The image tag carries the deploy count, so every redeploy cuts a new
// revision.
func runConfig(id functionName, fn *driver.Gen2Function, service string) rundrv.ServiceConfig {
	sc := fn.ServiceConfig
	image := id.location + "-docker.pkg.dev/" + id.project + "/" + gcfArtifactsRepo + "/" + service +
		":version_" + strconv.Itoa(fn.Revision)

	labels := maps.Clone(fn.Labels)
	if labels == nil {
		labels = map[string]string{}
	}

	labels[labelManagedBy] = managedByFuncs

	return rundrv.ServiceConfig{
		Name:     service,
		Location: id.location,
		Project:  id.project,
		Ingress:  runIngress(sc.IngressSettings),
		Containers: []rundrv.Container{{
			Image: image,
			Env:   runEnv(sc),
			Resources: &rundrv.ResourceRequirements{
				Limits: map[string]string{"cpu": sc.AvailableCPU, "memory": sc.AvailableMemory},
			},
		}},
		ServiceAccount:                sc.ServiceAccountEmail,
		Timeout:                       strconv.Itoa(sc.TimeoutSeconds) + "s",
		MaxInstanceRequestConcurrency: sc.MaxInstanceRequestConcurrency,
		Scaling: &rundrv.ServiceScaling{
			MinInstanceCount: sc.MinInstanceCount,
			MaxInstanceCount: sc.MaxInstanceCount,
		},
		Labels:      labels,
		Annotations: map[string]string{rundrv.AnnotationFunctionID: id.function},

		FunctionDeploy: true,
	}
}

func runEnv(sc *driver.Gen2ServiceConfig) []rundrv.EnvVar {
	env := make([]rundrv.EnvVar, 0, len(sc.EnvironmentVariables)+len(sc.SecretEnvironmentVariables))

	for _, k := range slices.Sorted(maps.Keys(sc.EnvironmentVariables)) {
		env = append(env, rundrv.EnvVar{Name: k, Value: sc.EnvironmentVariables[k]})
	}

	for _, s := range sc.SecretEnvironmentVariables {
		env = append(env, rundrv.EnvVar{Name: s.Key, Secret: s.Secret, SecretVersion: s.Version})
	}

	return env
}

func runIngress(setting string) string {
	switch setting {
	case ingressInternal:
		return runIngressVPC
	case ingressGCLB:
		return runIngressLB
	}

	return runIngressAll
}
