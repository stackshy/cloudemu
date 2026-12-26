package cloudfunctions

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"path"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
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

// functionID is a parsed function name.
type functionID struct {
	project, location, function string
}

func parseFunctionID(name string) (functionID, error) {
	parts := strings.Split(name, "/")

	const nameParts = 6 // projects/{p}/locations/{l}/functions/{f}

	if len(parts) != nameParts || parts[0] != "projects" || parts[2] != "locations" || parts[4] != "functions" {
		return functionID{}, cerrors.Newf(cerrors.InvalidArgument,
			"function.name: %q is not projects/{project}/locations/{location}/functions/{function}.", name)
	}

	return functionID{project: parts[1], location: parts[3], function: parts[5]}, nil
}

func (id functionID) parent() string { return "projects/" + id.project + "/locations/" + id.location }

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

	if err = validateGen2(&fn); err != nil {
		return nil, err
	}

	release := m.deploys.HoldKeys(ctx, id.function)
	defer release()

	fn = fn.Clone()
	fn.Revision = 1
	m.completeGen2(&fn, id, true)

	if _, err = m.CreateFunction(ctx, m.gen2Config(id.function, &fn)); err != nil {
		return nil, err
	}

	if err = m.deployRun(ctx, id, &fn); err != nil {
		_ = m.DeleteFunction(ctx, id.function)

		return nil, err
	}

	m.gen2.Set(name, fn)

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
	ctx context.Context, name string, fn driver.Gen2Function, mask []string,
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

	next, patch := stored.Clone(), fn.Clone()
	next.Revision++

	mergeGen2(&next, &patch, newUpdateMask(mask))

	if err = validateGen2(&next); err != nil {
		return nil, err
	}

	m.completeGen2(&next, id, false)

	if err = m.deployRun(ctx, id, &next); err != nil {
		return nil, err
	}

	// NotFound when the portable function was deleted through the Go library.
	if _, err = m.UpdateFunction(ctx, id.function, m.gen2Config(id.function, &next)); err != nil {
		return nil, err
	}

	m.gen2.Set(name, next)

	next = next.Clone()

	return &next, nil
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
	if err = m.DeleteFunction(ctx, id.function); err != nil && !cerrors.IsNotFound(err) {
		return nil, err
	}

	m.gen2.Delete(name)

	return &fn, nil
}

func validateGen2(fn *driver.Gen2Function) error {
	var runtime string
	if fn.BuildConfig != nil {
		runtime = fn.BuildConfig.Runtime
	}

	if err := ValidateRuntime("function.build_config.runtime", runtime); err != nil {
		return err
	}

	if fn.EventTrigger != nil {
		return ValidateGen2EventTrigger(fn.EventTrigger.EventType)
	}

	return nil
}

// gen2Config is the portable function behind fn, which runs when fn is
// invoked. Memory stays unset: it has no exact value in the portable unit.
func (m *Mock) gen2Config(name string, fn *driver.Gen2Function) driver.FunctionConfig {
	cfg := driver.FunctionConfig{
		Name: name, Runtime: fn.BuildConfig.Runtime, Handler: fn.BuildConfig.EntryPoint,
		Timeout:     fn.ServiceConfig.TimeoutSeconds,
		Environment: mergeGen2Env(fn.BuildConfig.EnvironmentVariables, fn.ServiceConfig.EnvironmentVariables),
	}

	if code := m.gen2Source(fn); len(code) > 0 {
		cfg.Code = code
		cfg.Framework = frameworkHTTP
	}

	return cfg
}

// mergeGen2Env puts the runtime environment over the build environment. It is
// nil when both are empty, so an update leaves the stored one alone.
func mergeGen2Env(build, service map[string]string) map[string]string {
	if len(build) == 0 && len(service) == 0 {
		return nil
	}

	out := make(map[string]string, len(build)+len(service))
	for k, v := range build {
		out[k] = v
	}

	for k, v := range service {
		out[k] = v
	}

	return out
}

// gen2Source takes the source of fn out of its upload slot. There is none when
// the source is in a bucket of the client's or was deployed before; without
// code the function echoes its request.
func (m *Mock) gen2Source(fn *driver.Gen2Function) []byte {
	if fn.BuildConfig.Source == nil || fn.BuildConfig.Source.StorageSource == nil {
		return nil
	}

	src := fn.BuildConfig.Source.StorageSource
	if !strings.HasPrefix(src.Bucket, driver.Gen2UploadBucketPrefix) {
		return nil
	}

	code := m.uploads.take(strings.TrimSuffix(src.Object, ".zip"))

	return code.Bytes()
}

// completeGen2 fills in what the service decides on a deploy: identity, times,
// build, and a default for every setting left out.
func (m *Mock) completeGen2(fn *driver.Gen2Function, id functionID, create bool) {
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

func completeServiceConfig(sc *driver.Gen2ServiceConfig, id functionID) {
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
func completeEventTrigger(et *driver.Gen2EventTrigger, id functionID) {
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
