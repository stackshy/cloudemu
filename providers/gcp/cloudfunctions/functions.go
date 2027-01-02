// Package cloudfunctions provides an in-memory mock implementation of Google Cloud Functions.
package cloudfunctions

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
	"github.com/stackshy/cloudemu/v2/services/serverless/funcengine"
)

// Compile-time check that Mock implements driver.Serverless.
var _ driver.Serverless = (*Mock)(nil)

// functionNameDim is the metric dimension that names a function.
const functionNameDim = "function_name"

// initialVersion is the starting generation number for published versions.
const initialVersion = 1

const (
	defaultBatchSize = 10
	stateEnabled     = "Enabled"
	stateDisabled    = "Disabled"
	stateActive      = "ACTIVE"
	timeFormat       = "2006-01-02T15:04:05Z"
)

type versionData struct {
	config    driver.FunctionConfig
	version   string
	codeSHA   string
	createdAt string
}

type aliasData struct {
	alias driver.Alias
}

type layerData struct {
	versions *memstore.Store[*driver.LayerVersion] //clonegen:share
	nextVer  int
}

type funcData struct {
	info         driver.FunctionInfo
	engineBacked bool // real code deployed to the configured FunctionEngine
	refused      bool // its create was refused and it could not be removed
	// cleanupPending says that the engine still holds a deployment the function
	// no longer has, which could not be removed. It is not invoked.
	cleanupPending bool
	// code and framework are the deployed package, kept to deploy it again
	// after a restore.
	code        memstore.Body
	framework   string
	versions    []*versionData
	nextVersion int
	aliases     *memstore.Store[*aliasData] //clonegen:share
	concurrency *driver.ConcurrencyConfig
}

// inEngine reports whether the engine may hold a deployment of the function.
func (fd *funcData) inEngine() bool { return fd.engineBacked || fd.cleanupPending }

// Mock is an in-memory mock implementation of Google Cloud Functions.
type Mock struct {
	funcs   *memstore.Store[funcData]
	gen1    *memstore.Store[driver.Gen1Metadata] // by full resource name, like gen2
	gen2    *memstore.Store[driver.Gen2Function]
	deploys idempotency.Keys // short names of the functions being deployed or updated
	// gen1Patches holds the 1st gen functions being patched.
	gen1Patches idempotency.Keys
	run         RunServices // optional: Cloud Run, where 2nd gen functions run
	layers      *memstore.Store[*layerData]
	mappings    *memstore.Store[*driver.EventSourceMappingInfo]
	opts        *config.Options
	handlersMu  sync.RWMutex
	handlers    map[string]driver.HandlerFunc
	monitoring  mondriver.Monitoring
	logs        logdriver.Logging // optional: Cloud Logging sink for invocation logs
	// mu guards PublishVersion's read-modify-write on funcData, and claiming a
	// function name.
	mu      sync.Mutex
	uploads sourceUploads
	objects ObjectStore // optional: Cloud Storage, where sources are read and v2 uploads go
	// projectNumber is optional: the number of a project ID, "" when unknown.
	projectNumber func(project string) string
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

// SetProjectNumbers wires the lookup of a project's number, which names its
// default service account.
func (m *Mock) SetProjectNumbers(fn func(project string) string) { m.projectNumber = fn }

// SetLogSink wires the Cloud Logging target that Invoke writes each
// invocation's execution log lines (and any captured stdout/stderr) into.
// Safe to leave unset: invocation-log surfacing is then skipped.
func (m *Mock) SetLogSink(l logdriver.Logging) {
	m.logs = l
}

//nolint:unparam // value kept as parameter for API consistency with other service emitMetric helpers.
func (m *Mock) emitMetric(ctx context.Context, metricName string, value float64, dims map[string]string) {
	if m.monitoring == nil {
		return
	}

	_ = m.monitoring.PutMetricData(ctx, []mondriver.MetricDatum{
		{
			Namespace:  "cloudfunctions.googleapis.com",
			MetricName: metricName,
			Value:      value,
			Unit:       metricUnit(metricName),
			Dimensions: dims,
			Timestamp:  m.opts.Clock.Now(),
		},
	})
}

// metricUnit is the Cloud Monitoring unit of a function metric.
// execution_times is in nanoseconds. The counts are unit "1".
func metricUnit(name string) string {
	if name == "function/execution_times" {
		return "ns"
	}

	return "1"
}

// New creates a new Cloud Functions mock.
func New(opts *config.Options) *Mock {
	return &Mock{
		funcs:    memstore.New[funcData](),
		gen1:     memstore.New[driver.Gen1Metadata](),
		gen2:     memstore.New[driver.Gen2Function](),
		layers:   memstore.New[*layerData](),
		mappings: memstore.New[*driver.EventSourceMappingInfo](),
		opts:     opts,
		handlers: make(map[string]driver.HandlerFunc),
	}
}

// CreateFunction implements driver.Serverless. A function created through it is
// a 1st gen one, so the 1st gen rules apply.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateFunction(ctx context.Context, cfg driver.FunctionConfig) (*driver.FunctionInfo, error) {
	if key := cfg.Name; functionResourcePattern.MatchString(key) {
		id, err := parseFunctionID(key)
		if err != nil {
			return nil, err
		}

		if err := m.checkLocation(id.location, EnvironmentGen1); err != nil {
			return nil, err
		}
	}

	if err := ValidateFunctionName(functionID(cfg.Name)); err != nil {
		return nil, err
	}

	// A create must not land in the middle of an update that may restore the
	// engine.
	release := m.deploys.HoldKeys(ctx, functionID(cfg.Name))
	defer release()

	if err := m.removeRefused(ctx, cfg.Name); err != nil {
		return nil, err
	}

	// A duplicate answers AlreadyExists whatever else the request says.
	if m.nameTaken(cfg.Name) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "function %s already exists", functionID(cfg.Name))
	}

	if err := m.validateRuntime("function.runtime", cfg.Runtime, ""); err != nil {
		return nil, err
	}

	if err := checkGen1Config(&cfg); err != nil {
		return nil, err
	}

	return m.createFunction(ctx, cfg)
}

// createFunction stores and deploys the portable function behind either
// generation.
//
//nolint:gocritic // hugeParam: works on its own copy.
func (m *Mock) createFunction(ctx context.Context, cfg driver.FunctionConfig) (*driver.FunctionInfo, error) {
	if err := checkArchive(&cfg); err != nil {
		return nil, err
	}

	// Fast-path check: avoids the deploy call for the common (non-racing)
	// duplicate-name case, but does not by itself prevent two concurrent
	// creates of the same name both passing. That guard is the claim below,
	// which checks and stores the name under one lock.
	id := functionID(cfg.Name)

	if m.nameTaken(cfg.Name) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "function %s already exists", id)
	}

	env := make(map[string]string, len(cfg.Environment))
	for k, v := range cfg.Environment {
		env[k] = v
	}

	tags := make(map[string]string, len(cfg.Tags))
	for k, v := range cfg.Tags {
		tags[k] = v
	}

	info := driver.FunctionInfo{
		Name: id, ARN: m.functionARN(cfg.Name), Runtime: cfg.Runtime, Handler: cfg.Handler,
		Memory: cfg.Memory, Timeout: cfg.Timeout, State: stateActive,
		Environment: env, Tags: tags,
		LastModified: m.opts.Clock.Now().UTC().Format(time.RFC3339),
	}

	fd := funcData{
		info:        info,
		nextVersion: initialVersion,
		aliases:     memstore.New[*aliasData](),
	}
	if len(cfg.Code) > 0 {
		fd.code, fd.framework = memstore.NewBody(cfg.Code), cfg.Framework
	}

	// Claim the name atomically BEFORE deploying to the engine. funcengine's
	// Deploy/Remove are keyed by name only (no per-create handle), so if two
	// concurrent creates both deployed first and then raced the claim, the
	// losing racer's "cleanup" Remove(name) would tear down whatever is
	// currently registered under that name, which can be the WINNER's
	// deployment, leaving it engineBacked but with no live deployment behind
	// it. Reserving the name first guarantees only the actual owner of the
	// name ever calls Deploy/Remove for it, so a losing racer touches no
	// engine state at all.
	if !m.claim(cfg.Name, &fd) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "function %s already exists", id)
	}

	engineBacked, err := funcengine.Deploy(ctx, m.opts.FunctionEngine, &cfg)
	if err != nil {
		// We own the name (the claim succeeded above): roll back our own
		// reservation rather than leaving a store entry with no code deployed.
		m.funcs.Delete(cfg.Name)

		return nil, cerrors.Newf(cerrors.InvalidArgument, "deploy function %s: %v", id, err)
	}

	if engineBacked && !m.funcs.Update(cfg.Name, func(cur funcData) funcData {
		cur.engineBacked = true
		return cur
	}) {
		// The entry was deleted concurrently (e.g. a racing DeleteFunction) after
		// we claimed the name but before the deploy landed. We are still the
		// deploy's owner, so best-effort tear it down rather than leaking it.
		_ = funcengine.Remove(ctx, m.opts.FunctionEngine, cfg.Name)
	}

	result := fd.Clone().info

	return &result, nil
}

// DeleteFunction implements driver.Serverless. It waits for a running deploy of
// the function, which could otherwise put it back into the engine.
func (m *Mock) DeleteFunction(ctx context.Context, name string) error {
	release := m.deploys.HoldKeys(ctx, functionID(name))
	defer release()

	return m.deleteFunction(ctx, name)
}

// deleteFunction is DeleteFunction for a caller that holds the deploy key.
func (m *Mock) deleteFunction(ctx context.Context, name string) error {
	key, fd, err := m.lookup(name)
	if err != nil {
		return err
	}

	if fd.inEngine() {
		if err := funcengine.Remove(ctx, m.opts.FunctionEngine, key); err != nil {
			return cerrors.Newf(cerrors.Internal, "remove function %s: %v", name, err)
		}
	}

	m.funcs.Delete(key)

	return nil
}

// dropRefused removes the function of a create that was refused after its
// deploy. One that cannot be removed is kept, so that a delete or another
// create can try again, but it is not invoked. The caller holds the deploy key.
func (m *Mock) dropRefused(ctx context.Context, name string, refusal error) error {
	err := m.deleteFunction(context.WithoutCancel(ctx), name)
	if err == nil || cerrors.IsNotFound(err) {
		return refusal
	}

	m.funcs.Update(name, func(cur funcData) funcData {
		cur.refused = true
		return cur
	})

	return cerrors.Newf(cerrors.Internal, "%v; the refused deployment could not be removed: %v", refusal, err)
}

// removeRefused removes what a refused create left under name. The caller holds
// the deploy key.
func (m *Mock) removeRefused(ctx context.Context, name string) error {
	if fd, ok := m.funcs.Get(name); !ok || !fd.refused {
		return nil
	}

	return m.deleteFunction(ctx, name)
}

func (m *Mock) GetFunction(_ context.Context, name string) (*driver.FunctionInfo, error) {
	_, fd, err := m.lookup(name)
	if err != nil {
		return nil, err
	}

	info := fd.Clone().info

	return &info, nil
}

// FunctionSource implements driver.GCPFunctions. It returns a copy of the
// deployment package the function was last deployed with. A function deployed
// without one has none to return. With a version, the function must be at it.
// No deploy or patch runs between that check and the read.
func (m *Mock) FunctionSource(ctx context.Context, name, version string) ([]byte, error) {
	release := m.holdGen1(ctx, name)
	defer release()

	shared := m.deploys.ShareKey(ctx, functionID(name))
	defer shared()

	if version != "" {
		meta, err := m.Gen1Metadata(ctx, name)
		if err != nil {
			return nil, err
		}

		if err := m.CheckFunctionRevision(name, version, strconv.FormatInt(meta.Version, 10)); err != nil {
			return nil, err
		}
	}

	_, fd, err := m.lookup(name)
	if err != nil {
		return nil, err
	}

	if fd.code.Len() == 0 {
		return nil, cerrors.Newf(cerrors.NotFound, "function %s has no source archive to download", functionID(name))
	}

	return bytes.Clone(fd.code.Bytes()), nil
}

// redeploy updates a function and returns how to take the update back, for a
// deploy whose next step fails. The caller holds the deploy key of the function.
func (m *Mock) redeploy(ctx context.Context, name string, cfg *driver.FunctionConfig) (revert func() error, err error) {
	key, old, err := m.lookup(name)
	if err != nil {
		return nil, err
	}

	if _, err = m.updateFunction(ctx, name, *cfg); err != nil {
		return nil, err
	}

	return func() error { return m.revertDeploy(context.WithoutCancel(ctx), key, &old) }, nil
}

// revertDeploy restores the settings and package of old, and puts the engine
// back to them.
func (m *Mock) revertDeploy(ctx context.Context, key string, old *funcData) error {
	var now funcData

	if !m.funcs.Update(key, func(cur funcData) funcData {
		now = cur
		cur.info, cur.engineBacked = old.info, old.engineBacked
		cur.code, cur.framework = old.code, old.framework

		return cur
	}) {
		return nil // deleted meanwhile
	}

	if !old.engineBacked {
		if !now.engineBacked {
			return nil
		}

		if err := funcengine.Remove(ctx, m.opts.FunctionEngine, key); err != nil {
			m.funcs.Update(key, func(cur funcData) funcData {
				cur.cleanupPending = true
				return cur
			})

			return err
		}

		return nil
	}

	if old.code.Len() == 0 || sameDeployment(&now, old) {
		return nil
	}

	_, err := funcengine.Deploy(ctx, m.opts.FunctionEngine, &driver.FunctionConfig{
		Name: key, Runtime: old.info.Runtime, Handler: old.info.Handler, Framework: old.framework,
		Code: old.code.Bytes(), Environment: old.info.Environment, Timeout: old.info.Timeout,
	})
	if err != nil {
		// The engine must not go on running the refused package. The function
		// stays engine-backed, so calls fail until a deploy or a restore works.
		return errors.Join(err, funcengine.Remove(ctx, m.opts.FunctionEngine, key))
	}

	return nil
}

// sameDeployment reports whether the engine runs a and b the same way.
func sameDeployment(a, b *funcData) bool {
	return a.engineBacked == b.engineBacked && a.framework == b.framework &&
		bytes.Equal(a.code.Bytes(), b.code.Bytes()) && !changesExecution(&a.info, &b.info)
}

// dropSource forgets the deployment package of a function and takes it out of
// the engine, for a deploy from a source that has none.
func (m *Mock) dropSource(ctx context.Context, name string) error {
	key, fd, err := m.lookup(name)
	if err != nil {
		return nil // deleted meanwhile
	}

	if fd.inEngine() {
		if err := funcengine.Remove(ctx, m.opts.FunctionEngine, key); err != nil {
			return cerrors.Newf(cerrors.Internal, "remove function %s: %v", name, err)
		}
	}

	m.funcs.Update(key, func(cur funcData) funcData {
		cur.code, cur.framework, cur.engineBacked, cur.cleanupPending = memstore.Body{}, "", false, false
		return cur
	})

	return nil
}

// changesExecution reports whether the engine runs a function differently with
// the settings of next.
func changesExecution(cur, next *driver.FunctionInfo) bool {
	return cur.Runtime != next.Runtime || cur.Handler != next.Handler || cur.Timeout != next.Timeout ||
		!maps.Equal(cur.Environment, next.Environment)
}

func (m *Mock) ListFunctions(_ context.Context) ([]driver.FunctionInfo, error) {
	all := m.funcs.All()
	infos := make([]driver.FunctionInfo, 0, len(all))

	for i := range all {
		infos = append(infos, all[i].Clone().info)
	}

	return infos, nil
}

// UpdateFunction implements driver.Serverless. It applies the 1st gen rules to
// the settings it is given.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) UpdateFunction(ctx context.Context, name string, cfg driver.FunctionConfig) (*driver.FunctionInfo, error) {
	// A 2nd gen deploy that fails restores what it found, so an update must not
	// land in the middle of one.
	release := m.deploys.HoldKeys(ctx, functionID(name))
	defer release()

	if _, _, err := m.lookup(name); err != nil {
		return nil, err
	}

	if cfg.Runtime != "" {
		if err := m.validateRuntime("function.runtime", cfg.Runtime, ""); err != nil {
			return nil, err
		}
	}

	if err := checkGen1Config(&cfg); err != nil {
		return nil, err
	}

	return m.updateFunction(ctx, name, cfg)
}

// deployUpdate re-deploys to the engine with the post-merge runtime and handler,
// so the function runs the new code, not the stale deployment. It returns the
// deployed code, which is empty when nothing was deployed.
func (m *Mock) deployUpdate(
	ctx context.Context, key string, fd *funcData, info *driver.FunctionInfo, cfg *driver.FunctionConfig,
) (code []byte, framework string, backed bool, err error) {
	code, framework = cfg.Code, cfg.Framework

	// New settings of a deployed function need the kept package deployed again.
	if len(code) == 0 && fd.engineBacked && fd.code.Len() > 0 && changesExecution(&fd.info, info) {
		code, framework = fd.code.Bytes(), fd.framework
	}

	if len(code) == 0 {
		return nil, framework, fd.engineBacked, nil
	}

	backed, err = funcengine.Deploy(ctx, m.opts.FunctionEngine, &driver.FunctionConfig{
		Name: key, Runtime: info.Runtime, Handler: info.Handler, Framework: framework,
		Code: code, Environment: info.Environment, Timeout: info.Timeout,
	})
	if err != nil {
		return nil, "", false, cerrors.Newf(cerrors.InvalidArgument, "deploy function %s: %v", info.Name, err)
	}

	return code, framework, backed, nil
}

// applyToEngine brings the engine in line with an update: it removes the
// deployment of a dropped source and deploys the package otherwise.
func (m *Mock) applyToEngine(
	ctx context.Context, name, key string, fd *funcData, info *driver.FunctionInfo, cfg *driver.FunctionConfig, drop bool,
) (code []byte, framework string, backed bool, err error) {
	if !drop {
		return m.deployUpdate(ctx, key, fd, info, cfg)
	}

	if !fd.inEngine() {
		return nil, "", false, nil
	}

	if err := funcengine.Remove(ctx, m.opts.FunctionEngine, key); err != nil {
		return nil, "", false, cerrors.Newf(cerrors.Internal, "remove function %s: %v", name, err)
	}

	return nil, "", false, nil
}

// recordDeploy stores what an update did to the deployed package.
func (fd *funcData) recordDeploy(drop bool, code []byte, framework string, backed bool) {
	if drop {
		fd.code, fd.framework, fd.engineBacked, fd.cleanupPending = memstore.Body{}, "", false, false
	}

	if len(code) == 0 {
		return
	}

	fd.engineBacked = backed
	// A deploy the engine took replaces the leftover.
	fd.cleanupPending = fd.cleanupPending && !backed
	fd.code, fd.framework = memstore.NewBody(code), framework
}

// updateFunction writes a deploy of either generation to the portable function.
//
//nolint:gocritic // hugeParam: works on its own copy.
func (m *Mock) updateFunction(ctx context.Context, name string, cfg driver.FunctionConfig) (*driver.FunctionInfo, error) {
	if err := checkArchive(&cfg); err != nil {
		return nil, err
	}

	key, fd, err := m.lookup(name)
	if err != nil {
		return nil, err
	}

	info := fd.info
	applyConfigUpdates(&info, cfg)
	info.LastModified = m.opts.Clock.Now().UTC().Format(time.RFC3339)

	// A source without code takes the place of the deployed package, which must
	// not be deployed again with the new settings.
	drop := cfg.DropSource && len(cfg.Code) == 0

	// These external calls happen outside the store lock (they may be slow),
	// based on the fd snapshot read above; the write-back below is what must be
	// atomic.
	code, framework, backed, err := m.applyToEngine(ctx, name, key, &fd, &info, &cfg, drop)
	if err != nil {
		return nil, err
	}

	deployed := len(code) > 0

	// Update applies the merge under the store's write lock, so a concurrent
	// DeleteFunction (Get+Delete) can't be interleaved between our read and this
	// write: either the delete lands first and this reports NotFound (below),
	// leaving the entry gone, or this write lands first and the delete then
	// removes it cleanly, never a stale resurrection of a deleted entry.
	var result driver.FunctionInfo

	ok := m.funcs.Update(key, func(cur funcData) funcData {
		applyConfigUpdates(&cur.info, cfg)
		cur.info.LastModified = info.LastModified

		cur.recordDeploy(drop, code, framework, backed)

		result = cur.Clone().info

		return cur
	})
	if !ok {
		// The entry was deleted concurrently between our read and this write; do
		// not resurrect it. Best-effort tear down the engine deployment we just
		// made, mirroring DeleteFunction's own cleanup.
		if deployed && backed {
			_ = funcengine.Remove(ctx, m.opts.FunctionEngine, key)
		}

		return nil, cerrors.Newf(cerrors.NotFound, "function %s not found", info.Name)
	}

	return &result, nil
}

func (m *Mock) Invoke(ctx context.Context, input driver.InvokeInput) (*driver.InvokeOutput, error) {
	key, fd, err := m.lookup(input.FunctionName)
	if err != nil {
		return nil, err
	}

	id := fd.info.Name

	if fd.refused {
		return nil, cerrors.Newf(cerrors.FailedPrecondition, "function %s was refused by its deploy and awaits removal", id)
	}

	h := m.handlerFor(key)
	if h == nil && fd.engineBacked {
		return m.invokeEngine(ctx, key, input.Payload)
	}

	if h == nil {
		// The emulator can't execute uploaded function code, so with no Go
		// handler registered we return a successful stub echoing the request
		// payload rather than a FunctionError, mirroring the AWS Lambda
		// provider so identical cross-provider tests behave the same.
		noHandlerDims := map[string]string{functionNameDim: id}
		m.emitMetric(ctx, "function/execution_count", 1, noHandlerDims)
		m.emitMetric(ctx, "function/execution_times", 1, noHandlerDims)
		m.surfaceInvokeLogs(ctx, id, "", "")

		payload := input.Payload
		if len(payload) == 0 {
			payload = []byte("{}")
		}

		return &driver.InvokeOutput{StatusCode: 200, Payload: payload}, nil
	}

	dims := map[string]string{functionNameDim: id}

	payload, err := h(lifecycle.WithoutBoundary(ctx), input.Payload)
	if err != nil {
		m.emitMetric(ctx, "function/execution_count", 1, dims)
		m.emitMetric(ctx, "function/execution_times", 1, dims)
		m.emitMetric(ctx, "function/error_count", 1, dims)
		m.surfaceInvokeLogs(ctx, id, "", err.Error())

		return &driver.InvokeOutput{StatusCode: 500, Error: err.Error()}, nil
	}

	m.emitMetric(ctx, "function/execution_count", 1, dims)
	m.emitMetric(ctx, "function/execution_times", 1, dims)
	m.surfaceInvokeLogs(ctx, id, "", "")

	return &driver.InvokeOutput{StatusCode: 200, Payload: payload}, nil
}

// invokeEngine runs a function whose code was deployed to the configured
// FunctionEngine and records the same metrics as a real handler invocation. A
// handler that raised is reported via out.Error (HTTP stays 200), mirroring the
// AWS Lambda provider.
func (m *Mock) invokeEngine(ctx context.Context, key string, payload []byte) (*driver.InvokeOutput, error) {
	id := functionID(key)
	dims := map[string]string{functionNameDim: id}

	out, err := funcengine.Invoke(ctx, m.opts.FunctionEngine, key, payload)
	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "invoke function %s: %v", id, err)
	}

	m.emitMetric(ctx, "function/execution_count", 1, dims)
	m.emitMetric(ctx, "function/execution_times", 1, dims)

	if out.Error != "" {
		m.emitMetric(ctx, "function/error_count", 1, dims)
	}

	m.surfaceInvokeLogs(ctx, id, out.Logs, out.Error)

	return out, nil
}

// RegisterHandler plugs a Go handler in for a function. A resource name selects
// the function of one project and location, a bare id every function with that
// id.
//
//cloudemu:nointercept installs a Go handler for library users; no Cloud Functions operation
func (m *Mock) RegisterHandler(name string, handler driver.HandlerFunc) {
	m.handlersMu.Lock()
	defer m.handlersMu.Unlock()

	m.handlers[name] = handler
}

// applyConfigUpdates applies non-zero config fields to the function info.
//
//nolint:gocritic // hugeParam: config passed by value intentionally for snapshot semantics.
func applyConfigUpdates(info *driver.FunctionInfo, cfg driver.FunctionConfig) {
	if cfg.Runtime != "" {
		info.Runtime = cfg.Runtime
	}

	if cfg.Handler != "" {
		info.Handler = cfg.Handler
	}

	if cfg.Memory != 0 {
		info.Memory = cfg.Memory
	}

	if cfg.Timeout != 0 {
		info.Timeout = cfg.Timeout
	}

	if cfg.Environment != nil {
		info.Environment = maps.Clone(cfg.Environment)
	}

	if cfg.Tags != nil {
		info.Tags = maps.Clone(cfg.Tags)
	}
}

func codeSHA(info *driver.FunctionInfo) string {
	data := fmt.Sprintf("%s:%s:%s", info.Name, info.Handler, info.Runtime)
	hash := sha256.Sum256([]byte(data))

	return fmt.Sprintf("%x", hash)
}

// A function is stored under the name it was created with. The REST API creates
// it by its resource name, projects/*/locations/*/functions/*, so one id can name
// a function in each project and location. The Go library may create it by the
// bare id: such a function has no location, so every resource name that ends in
// its id reaches it and nothing else can take the id.

var functionResourcePattern = regexp.MustCompile(`^projects/[^/]+/locations/[^/]+/functions/([^/]+)$`)

// functionID returns the function id in a resource name. Any other name is an id
// already.
func functionID(name string) string {
	if m := functionResourcePattern.FindStringSubmatch(name); m != nil {
		return m[1]
	}

	return name
}

// functionARN is the resource name of a function. One created by its bare id has
// a name without a location.
func (m *Mock) functionARN(name string) string {
	if functionResourcePattern.MatchString(name) {
		return name
	}

	return idgen.GCPID(m.opts.ProjectID, "functions", name)
}

// lookup finds a function by its resource name or its id, returning the key it
// is stored under. An id that names a function in several places is ambiguous.
func (m *Mock) lookup(name string) (string, funcData, error) {
	id := functionID(name)

	for _, key := range []string{name, id} {
		if fd, ok := m.funcs.Get(key); ok {
			return key, fd, nil
		}
	}

	if name == id {
		scoped := m.funcs.Filter(func(key string, _ funcData) bool { return functionID(key) == id })
		if len(scoped) > 1 {
			return "", funcData{}, cerrors.Newf(cerrors.InvalidArgument,
				"function id %s names a function in %d locations; use its resource name", id, len(scoped))
		}

		for key := range scoped {
			return key, scoped[key], nil
		}
	}

	return "", funcData{}, cerrors.Newf(cerrors.NotFound, "function %s not found", id)
}

// claim stores a new function unless its name is taken, reporting whether it did.
// A bare id is taken by a function with that id anywhere, and takes it from all.
func (m *Mock) claim(name string, fd *funcData) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	return !m.nameTaken(name) && m.funcs.SetIfAbsent(name, *fd)
}

func (m *Mock) nameTaken(name string) bool {
	id := functionID(name)
	if name != id {
		return m.funcs.Has(name) || m.funcs.Has(id)
	}

	return m.funcs.Any(func(key string, _ funcData) bool { return functionID(key) == id })
}

// handlerFor returns the Go handler of the function stored under key: the one
// registered for its resource name, else the one registered for its id.
func (m *Mock) handlerFor(key string) driver.HandlerFunc {
	m.handlersMu.RLock()
	defer m.handlersMu.RUnlock()

	if h := m.handlers[key]; h != nil {
		return h
	}

	return m.handlers[functionID(key)]
}
