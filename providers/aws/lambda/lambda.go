package lambda

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"maps"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
	"github.com/stackshy/cloudemu/v2/services/serverless/funcengine"
)

var (
	_ driver.Serverless                   = (*Mock)(nil)
	_ driver.LayerContents                = (*Mock)(nil)
	_ driver.LayerLocations               = (*Mock)(nil)
	_ driver.LambdaAccountSettings        = (*Mock)(nil)
	_ driver.LambdaTagger                 = (*Mock)(nil)
	_ driver.LambdaConfigurations         = (*Mock)(nil)
	_ driver.LambdaVersionDeleter         = (*Mock)(nil)
	_ driver.LambdaVersionConfigurations  = (*Mock)(nil)
	_ driver.LambdaWritePublisher         = (*Mock)(nil)
	_ driver.LambdaPolicyStatements       = (*Mock)(nil)
	_ driver.LambdaPermissions            = (*Mock)(nil)
	_ driver.LambdaLayerPermissions       = (*Mock)(nil)
	_ driver.LambdaCodeSigning            = (*Mock)(nil)
	_ driver.LambdaCodeSigningTagger      = (*Mock)(nil)
	_ driver.LambdaEventInvokeConfigs     = (*Mock)(nil)
	_ driver.LambdaProvisionedConcurrency = (*Mock)(nil)
	_ driver.LambdaFunctionURLs           = (*Mock)(nil)
	_ driver.LambdaFunctionURLResolver    = (*Mock)(nil)
)

// initialVersion is the starting version number for published versions.
const initialVersion = 1

const (
	defaultBatchSize = 10
	stateEnabled     = "Enabled"
	stateDisabled    = "Disabled"
	timeFormat       = "2006-01-02T15:04:05Z"
	// tracingModePassThrough is the AWS Lambda default X-Ray tracing mode.
	tracingModePassThrough = "PassThrough"
	// invokeTypeDryRun is the X-Amz-Invocation-Type value that validates
	// parameters and permissions (including the Qualifier) without running the
	// function.
	invokeTypeDryRun = "DryRun"
	// invokeTypeEvent is the asynchronous (fire-and-forget) invocation type. A
	// failed Event invoke routes its event to the DLQ / OnFailure destination
	// after retries are exhausted; a successful one may route to OnSuccess.
	invokeTypeEvent = "Event"
	// dryRunStatusCode is the HTTP 204 No Content a successful DryRun reports.
	dryRunStatusCode = 204
)

// AWS Lambda create-time defaults applied when the client omits the field:
// MemorySize defaults to 128 MB and Timeout to 3 seconds. See
// https://docs.aws.amazon.com/lambda/latest/api/API_CreateFunction.html
const (
	defaultMemoryMB    = 128
	defaultTimeoutSecs = 3
)

// AWS Lambda create-time range limits. MemorySize must be 128-10240 MB and
// Timeout must be 1-900 seconds; an out-of-range value is rejected with
// InvalidParameterValueException. The 10240 MB ceiling is the value the Lambda
// service actually enforces. The API reference's 32768 is only the wire-schema
// bound. See
// https://docs.aws.amazon.com/lambda/latest/dg/configuration-function-common.html
const (
	minMemoryMB    = 128
	maxMemoryMB    = 10240
	minTimeoutSecs = 1
	maxTimeoutSecs = 900
)

// validRuntimes is a snapshot of Runtime identifiers the real Lambda
// CreateFunction/UpdateFunctionConfiguration API enum accepts (current GA
// runtimes plus older values the service still allows on an existing
// function), used only to produce a helpful, AWS-shaped enum list in the
// rejection error. It is NOT the sole source of truth for what's accepted
// (see validateRuntime) because AWS ships new runtimes roughly twice a year
// (nodejs24.x, python3.14, java17.al2023, ... have all shipped since this
// list was last written) and a hardcoded enum silently goes stale, wrongly
// rejecting every real, currently-supported runtime it doesn't yet know
// about. See https://docs.aws.amazon.com/lambda/latest/api/API_CreateFunction.html
//
//nolint:gochecknoglobals // read-only lookup table, never mutated.
var validRuntimes = map[string]bool{
	"nodejs":          true,
	"nodejs4.3":       true,
	"nodejs6.10":      true,
	"nodejs8.10":      true,
	"nodejs10.x":      true,
	"nodejs12.x":      true,
	"nodejs14.x":      true,
	"nodejs16.x":      true,
	"nodejs18.x":      true,
	"nodejs20.x":      true,
	"nodejs22.x":      true,
	"nodejs24.x":      true,
	"nodejs26.x":      true,
	"java8":           true,
	"java8.al2":       true,
	"java8.al2023":    true,
	"java11":          true,
	"java11.al2023":   true,
	"java17":          true,
	"java17.al2023":   true,
	"java21":          true,
	"java25":          true,
	"python2.7":       true,
	"python3.6":       true,
	"python3.7":       true,
	"python3.8":       true,
	"python3.9":       true,
	"python3.10":      true,
	"python3.11":      true,
	"python3.12":      true,
	"python3.13":      true,
	"python3.14":      true,
	"python3.15":      true,
	"dotnetcore1.0":   true,
	"dotnetcore2.0":   true,
	"dotnetcore2.1":   true,
	"dotnetcore3.1":   true,
	"dotnet6":         true,
	"dotnet8":         true,
	"dotnet9":         true,
	"dotnet10":        true,
	"nodejs4.3-edge":  true,
	"go1.x":           true,
	"ruby2.5":         true,
	"ruby2.7":         true,
	"ruby3.2":         true,
	"ruby3.3":         true,
	"ruby3.4":         true,
	"ruby4.0":         true,
	"provided":        true,
	"provided.al2":    true,
	"provided.al2023": true,
}

// runtimeFamilyPattern matches the *shape* of a real Lambda runtime
// identifier: a known language-family prefix (nodejs/python/java/dotnet/
// ruby/go/provided) followed by a version/variant suffix (digits, dots,
// lowercase letters, e.g. "22.x", "3.14", ".al2023"). Real AWS ships new
// runtime versions within these same families a couple of times a year, so
// rejecting solely on the validRuntimes snapshot above would start wrongly
// rejecting brand-new, genuinely valid runtimes (e.g. nodejs24.x before this
// list was updated to include it) the moment AWS releases them. Validation
// therefore only rejects a Runtime that doesn't even match a known family,
// the "totally-fake-runtime" / typo case a real user actually hits, and
// accepts anything shaped like a real identifier even when it isn't yet in
// the explicit snapshot.
var runtimeFamilyPattern = regexp.MustCompile(`^(nodejs|python|java|dotnet|ruby|go|provided)[0-9a-z.]*$`)

// validateRuntime rejects a Runtime value that is neither a known snapshot
// entry nor shaped like a real Lambda runtime identifier (see
// runtimeFamilyPattern). An empty Runtime is allowed through (container-image
// PackageType functions omit it), matching real Lambda.
func validateRuntime(runtime string) error {
	if runtime == "" || validRuntimes[runtime] || runtimeFamilyPattern.MatchString(runtime) {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"value '%s' at 'runtime' failed to satisfy constraint: Member must satisfy enum value set: [%s]",
		runtime, strings.Join(sortedRuntimeNames(), ", "))
}

// sortedRuntimeNames returns validRuntimes' keys in a stable order so the
// error message above (and any test asserting on it) is deterministic.
func sortedRuntimeNames() []string {
	names := make([]string, 0, len(validRuntimes))
	for r := range validRuntimes {
		names = append(names, r)
	}

	sort.Strings(names)

	return names
}

type versionData struct {
	config     driver.FunctionConfig
	version    string
	codeSHA    string
	revisionID string
	createdAt  string
	// codeSize is the deployment-package size the version was cut from. A
	// published version is immutable, so it is frozen here rather than read
	// from the mutable $LATEST FunctionInfo.
	codeSize int64
	// description is the version's own description: the PublishVersion
	// Description override, or the function's description when none was given.
	description string
	// awsConfig freezes the AWS-only settings (VpcConfig, DeadLetterConfig,
	// TracingConfig, Architectures, EphemeralStorage, Layers) at publish time.
	awsConfig driver.AWSFunctionConfig
	// cutWhilePending marks the version CreateFunction(Publish=true) cut while
	// the function was still Pending creation; it reports Pending until creation
	// completes.
	cutWhilePending bool
	// updateWindow is the InProgress window of the update a Publish=true
	// UpdateFunctionCode cut this version with. Real Lambda reports that version
	// Pending (reason Creating) until the update completes. It is inactive for
	// every other version, which is Active/Successful. Like the function's own
	// settle windows it is not persisted.
	updateWindow settle.Window
}

// aliasData is one stored alias. Writes go through the aliases store's Mutate.
type aliasData struct {
	alias driver.Alias
}

// layerData is one stored layer. It changes only through the layers store's
// Mutate, so no reader and no snapshot sees a version without its zip, or a zip
// without its version.
type layerData struct {
	// versions holds the published versions by number.
	versions    map[string]*driver.LayerVersion
	nextVer     int
	permissions map[int]*layerVersionPolicy
	// content holds each version's zip bytes, so a function that imports the
	// layer gets its files.
	content map[int]memstore.Body
}

// layerVersionPolicy is one layer version's resource-based policy: the set of
// AddLayerVersionPermission statements keyed by StatementId, plus the revision
// id that changes on every add/remove (AWS's optimistic-concurrency guard for
// RevisionId-conditioned Add/RemoveLayerVersionPermission calls).
type layerVersionPolicy struct {
	statements map[string]driver.LayerPermissionStatement
	revisionID string
}

type funcData struct {
	info         driver.FunctionInfo
	engineBacked bool // real code deployed to the configured FunctionEngine
	// pkg is the $LATEST code and layers. A layer change redeploys from it.
	pkg         deploymentPackage //clonegen:share
	versions    []*versionData
	nextVersion int
	aliases     *memstore.Store[*aliasData] //clonegen:share
	concurrency *driver.ConcurrencyConfig
	// policies is the resource-based policy keyed by qualifier (normalized via
	// policyKey: "" and "$LATEST" collapse to the unqualified function policy),
	// then by statement id. AWS keeps a separate policy per version/alias.
	policies map[string]map[string]driver.PermissionStatement
	// urlConfigs holds the Function URL config keyed by qualifier (normalized
	// via policyKey: "" and "$LATEST" collapse to the unqualified $LATEST URL,
	// an alias name is kept as-is), matching AWS's one-URL-per-(function,
	// qualifier) scoping. Real Lambda rejects a numbered-version qualifier
	// outright. See validateFunctionURLQualifier.
	urlConfigs map[string]*driver.FunctionURLConfig
	// awsConfig holds the AWS-only settings (VpcConfig/DeadLetterConfig/
	// TracingConfig) applied through the AWSConfigurable optional interface, and
	// the Layers a create or update imported.
	awsConfig driver.AWSFunctionConfig
	// eventInvokeConfigs holds the asynchronous-invocation config keyed by
	// qualifier (normalized via policyKey: "" and "$LATEST" collapse to the
	// unqualified function config), matching AWS's per-version/alias scoping.
	eventInvokeConfigs map[string]driver.EventInvokeConfig
	// provisionedConcurrencyConfigs holds the provisioned-concurrency config
	// keyed by qualifier (a published version or alias name; unlike
	// eventInvokeConfigs, $LATEST/unqualified is rejected outright rather than
	// normalized, since real Lambda cannot attach provisioned concurrency to
	// the mutable $LATEST code).
	provisionedConcurrencyConfigs map[string]driver.ProvisionedConcurrencyConfig
	// codeSigningConfigARN is the code signing config attached to the function
	// (PutFunctionCodeSigningConfig), or "" when none is.
	codeSigningConfigARN string
	// engineName is the FunctionEngine key the function's current code is
	// deployed under; "" means the function name. Under AsyncSettle a code update
	// deploys to a fresh key, so the previous deployment keeps serving
	// invocations until the update completes (see prior).
	engineName string
	// prior is the function as it was before its latest update under
	// AsyncSettle. Invoke of $LATEST runs it while that update is InProgress,
	// as real Lambda does. nil until such an update; not persisted, like the
	// settle windows, so a restored function serves its current revision.
	prior *priorRevision
	// retired lists engine keys that no longer serve any invocation. They are
	// removed at the function's next code update or on delete.
	retired []string
}

// Mock is an in-memory mock implementation of AWS Lambda.
type Mock struct {
	funcs      *memstore.Store[funcData]
	layers     *memstore.Store[*layerData]
	mappings   *memstore.Store[*driver.EventSourceMappingInfo]
	opts       *config.Options
	handlersMu sync.RWMutex
	handlers   map[string]driver.HandlerFunc
	monitoring mondriver.Monitoring
	logs       logdriver.Logging // optional: CloudWatch Logs sink for invocation logs
	// dlqSQS / dlqSNS are the cross-service seams a failed asynchronous invoke
	// uses to route its event to the function's DeadLetterConfig queue/topic and
	// its OnFailure/OnSuccess async destinations. Both are optional: unset means
	// destination routing is silently skipped (library users without SQS/SNS are
	// unaffected). Delivery re-enters Lambda only through InvokeExternal, whose
	// recursion guard bounds any DLQ->function->DLQ loop.
	dlqSQS asyncSQSDeliverer
	dlqSNS asyncSNSPublisher
	// mu serializes every read-modify-write of a funcData entry in funcs. A
	// funcData value is copied out of the store, edited and written back, so an
	// unguarded writer can put back a stale copy and undo a concurrent change
	// (for example resurrect the policy of an alias DeleteAlias just removed).
	// Every method that writes funcs takes it; helpers called under it must not.
	//
	// Function-engine calls (Deploy/Remove) can take seconds, so they never run
	// under mu: the name is reserved in engineOps for the duration of the call
	// and the result is applied to the entry re-read under mu afterwards.
	mu sync.Mutex
	// engineOps maps a function name to the token of its in-flight engine
	// call (see engine_ops.go); engineSeq mints the tokens. Both under mu.
	engineOps map[string]uint64
	engineSeq uint64
	// draining maps an engine key whose deployment is being removed to the
	// function that retired it (see drain.go). Under mu.
	draining map[string]string
	// createSettle / updateSettle overlay the transient lifecycle a function
	// reports under config.Options.AsyncSettle: State Pending (keyed by function
	// name) until creation completes, and LastUpdateStatus InProgress until an
	// update completes. Both are inactive unless AsyncSettle is set, and, like
	// every other provider's settle windows, are not persisted: a restored
	// function reports its terminal state.
	createSettle *settle.Set
	updateSettle *settle.Set
	// cscs holds the code signing configs keyed by ARN.
	cscs *memstore.Store[driver.CodeSigningConfig]
	// inflightMu guards inflight, the number of invocations currently executing
	// per function name. It backs reserved-concurrency enforcement on Invoke.
	inflightMu sync.Mutex
	inflight   map[string]int
	// pins counts the invocations running on each engine deployment, so a
	// deployment a code update retired is removed only once they have finished.
	pins *deployPins
	// drains runs the removals that wait for those invocations; Close stops them.
	drains *lifecycle.Pool
	// locationKey signs the links to layer zips (see layer_location.go). It is
	// set once by New.
	locationKey []byte
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

// SetLogSink wires the CloudWatch Logs target that Invoke writes each
// invocation's START/END/REPORT lines (and any captured stdout/stderr) into,
// under the conventional /aws/lambda/<name> log group. Safe to leave unset.
// Invocation-log surfacing is then skipped, so library users are unaffected.
func (m *Mock) SetLogSink(l logdriver.Logging) {
	m.logs = l
}

func (m *Mock) emitMetric(ctx context.Context, metricName string, value float64, dims map[string]string) {
	if m.monitoring == nil {
		return
	}

	_ = m.monitoring.PutMetricData(ctx, []mondriver.MetricDatum{{
		Namespace: "AWS/Lambda", MetricName: metricName, Value: value, Unit: lambdaMetricUnit(metricName),
		Dimensions: dims, Timestamp: m.opts.Clock.Now(),
	}})
}

// lambdaMetricUnit returns the CloudWatch unit real Lambda publishes metricName
// with: Duration is Milliseconds; the invocation/error/throttle/concurrency
// metrics are Count.
func lambdaMetricUnit(metricName string) string {
	if metricName == "Duration" {
		return "Milliseconds"
	}

	return "Count"
}

// New creates a new Lambda mock.
func New(opts *config.Options) *Mock {
	return &Mock{
		funcs:     memstore.New[funcData](),
		layers:    memstore.New[*layerData](),
		mappings:  memstore.New[*driver.EventSourceMappingInfo](),
		opts:      opts,
		handlers:  make(map[string]driver.HandlerFunc),
		inflight:  make(map[string]int),
		engineOps: make(map[string]uint64),
		draining:  make(map[string]string),

		createSettle: settle.NewSet(),
		updateSettle: settle.NewSet(),
		cscs:         memstore.New[driver.CodeSigningConfig](),
		pins:         newDeployPins(),
		drains:       lifecycle.NewPool(opts, "lambda drain", maxDrains, lifecycle.DefaultQueue),
		locationKey:  newLocationKey(),
	}
}

//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateFunction(ctx context.Context, cfg driver.FunctionConfig) (*driver.FunctionInfo, error) {
	if err := checkFunctionName(cfg.Name); err != nil {
		return nil, err
	}

	// AWS applies documented create-time defaults when the client omits these:
	// MemorySize -> 128 MB, Timeout -> 3 s. Terraform/CDK read these back and see
	// a perpetual diff if the response reports 0.
	if cfg.Memory == 0 {
		cfg.Memory = defaultMemoryMB
	}

	if cfg.Timeout == 0 {
		cfg.Timeout = defaultTimeoutSecs
	}

	if err := validateFunctionLimits(cfg.Memory, cfg.Timeout); err != nil {
		return nil, err
	}

	if err := validateRuntime(cfg.Runtime); err != nil {
		return nil, err
	}

	if err := validateEnvironment(cfg.Environment); err != nil {
		return nil, err
	}

	layers, err := m.importLayers(cfg.Layers)
	if err != nil {
		return nil, err
	}

	arn := idgen.AWSARN("lambda", m.opts.Region, m.opts.AccountID, "function:"+cfg.Name)
	info := driver.FunctionInfo{
		Name: cfg.Name, ARN: arn, Runtime: cfg.Runtime, Handler: cfg.Handler,
		Role: cfg.Role, Description: cfg.Description,
		Memory: cfg.Memory, Timeout: cfg.Timeout, State: stateActive,
		Environment: maps.Clone(cfg.Environment), Tags: maps.Clone(cfg.Tags),
		LastModified: m.opts.Clock.Now().UTC().Format(time.RFC3339),
		CodeSHA256:   codeHash(cfg.Code), CodeSize: int64(len(cfg.Code)),
		Version: latestVersion, RevisionID: newRevisionID(),
	}

	return m.deployNewFunction(ctx, &cfg, info, layers)
}

// newFuncData is the stored state of a just-created function.
//
//nolint:gocritic // hugeParam: info is copied into the entry.
func newFuncData(info driver.FunctionInfo, pkg deploymentPackage, engineBacked bool) funcData {
	return funcData{
		info: info, engineBacked: engineBacked, pkg: pkg,
		nextVersion: initialVersion,
		aliases:     memstore.New[*aliasData](),
		// AWS always reports a TracingConfig, defaulting to PassThrough when the
		// client omits it.
		awsConfig: driver.AWSFunctionConfig{TracingConfig: &driver.TracingConfig{Mode: tracingModePassThrough}},
	}
}

// validateFunctionLimits enforces the AWS MemorySize (128-10240 MB) and Timeout
// (1-900 s) create-time ranges, returning an InvalidArgument error the wire
// layer maps to InvalidParameterValueException / HTTP 400.
func validateFunctionLimits(memory, timeout int) error {
	if memory < minMemoryMB || memory > maxMemoryMB {
		return cerrors.Newf(cerrors.InvalidArgument,
			"'memorySize' value %d must be >= %d and <= %d", memory, minMemoryMB, maxMemoryMB)
	}

	if timeout < minTimeoutSecs || timeout > maxTimeoutSecs {
		return cerrors.Newf(cerrors.InvalidArgument,
			"'timeout' value %d must be >= %d and <= %d", timeout, minTimeoutSecs, maxTimeoutSecs)
	}

	return nil
}

func (m *Mock) GetFunction(_ context.Context, name string) (*driver.FunctionInfo, error) {
	fd, ok := m.funcs.Get(name)
	if !ok {
		return nil, m.errFunctionNotFound(name, "")
	}

	info := fd.info
	info.Environment = maps.Clone(info.Environment)
	info.Tags = maps.Clone(info.Tags)
	m.observe(&info)

	return &info, nil
}

func (m *Mock) ListFunctions(_ context.Context) ([]driver.FunctionInfo, error) {
	all := m.funcs.All()
	infos := make([]driver.FunctionInfo, 0, len(all))

	for k := range all {
		info := all[k].info
		m.observe(&info)
		infos = append(infos, info)
	}

	return infos, nil
}

// codeDeploy is the outcome of a code update's engine deploy: whether the
// function is engine-backed afterwards, and the engine key the code went to.
type codeDeploy struct {
	backed bool
	key    string
}

// commitUpdate applies cfg and layers (nil: unchanged) to the stored function
// and writes it back. deployed,
// when set, is the engine state after a code deploy. Under AsyncSettle the
// function as it was before is kept as fd.prior, which Invoke serves until the
// update completes. Callers hold mu.
//
//nolint:gocritic // hugeParam: cfg is the by-value driver config.
func (m *Mock) commitUpdate(
	name string, cfg driver.FunctionConfig, layers *layerImports, deployed *codeDeploy,
) (*driver.FunctionInfo, error) {
	fd, ok := m.funcs.Get(name)
	if !ok {
		return nil, m.errFunctionNotFound(name, "")
	}

	// A configuration update is refused while the function is still Pending
	// creation or a previous update is InProgress (an AsyncSettle window or an
	// engine deploy), as real Lambda does. A code update was checked when it
	// reserved the name (reserveCodeUpdate) and is finalized here.
	if deployed == nil {
		if err := m.checkUpdatable(&fd); err != nil {
			return nil, err
		}
	}

	info, err := m.mergeUpdate(fd.info, cfg)
	if err != nil {
		return nil, err
	}

	// The update's InProgress window opens now; the prior revision serves
	// $LATEST invocations until it closes.
	m.keepPrior(&fd, m.beginUpdateSettle(name))
	fd.info = info
	fd.pkg = fd.pkg.with(cfg.Code, layers)

	if layers != nil {
		fd.awsConfig.Layers = layers.refs
	}

	if deployed != nil {
		fd.engineBacked = deployed.backed
		if deployed.backed {
			fd.engineName = engineNameFor(name, deployed.key)
		}
	}

	m.funcs.Set(name, fd)

	result := info
	m.observe(&result)

	return &result, nil
}

// mergeUpdate returns cur with cfg's non-zero fields applied, validated against
// the same real-Lambda constraints CreateFunction enforces, so a rejected
// update leaves the function's prior configuration untouched. Every update,
// configuration or code, mints a new revision, matching the RevisionId
// Terraform reads to detect drift.
//
//nolint:gocritic // hugeParam: cur and cfg are copied on purpose.
func (m *Mock) mergeUpdate(cur driver.FunctionInfo, cfg driver.FunctionConfig) (driver.FunctionInfo, error) {
	info := cur
	applyConfigUpdates(&info, cfg)

	if err := validateFunctionLimits(info.Memory, info.Timeout); err != nil {
		return driver.FunctionInfo{}, err
	}

	if err := validateRuntime(info.Runtime); err != nil {
		return driver.FunctionInfo{}, err
	}

	if err := validateEnvironment(info.Environment); err != nil {
		return driver.FunctionInfo{}, err
	}

	info.LastModified = m.opts.Clock.Now().UTC().Format(time.RFC3339)
	info.RevisionID = newRevisionID()

	if len(cfg.Code) > 0 {
		info.CodeSHA256 = codeHash(cfg.Code)
		info.CodeSize = int64(len(cfg.Code))
	}

	return info, nil
}

func (m *Mock) Invoke(ctx context.Context, input driver.InvokeInput) (*driver.InvokeOutput, error) {
	fd, ok := m.funcs.Get(input.FunctionName)
	if !ok {
		return nil, m.errFunctionNotFound(input.FunctionName, "")
	}

	// A function still Pending creation cannot be invoked
	// (ResourceConflictException), matching real Lambda.
	if err := m.checkInvocable(&fd); err != nil {
		return nil, err
	}

	executedVersion, err := m.resolveQualifier(&fd, input.Qualifier, input.Payload)
	if err != nil {
		return nil, err
	}

	// While an update is InProgress, $LATEST still runs the code and
	// configuration it had before the update.
	fd = m.servedRevision(&fd, executedVersion)

	// A DryRun validates the function, qualifier, and permissions but runs
	// nothing and emits no metrics: resolveQualifier above has already rejected
	// an unknown alias/version with ResourceNotFoundException, so a DryRun that
	// reaches here is valid and reports 204 No Content.
	if input.InvokeType == invokeTypeDryRun {
		return &driver.InvokeOutput{StatusCode: dryRunStatusCode, ExecutedVersion: executedVersion}, nil
	}

	// Enforce reserved concurrency: an invoke that would push the in-flight count
	// past the function's reserved limit is throttled instead of executed.
	// release returns the slot once this invocation completes.
	release, err := m.reserveInvocationSlot(&fd, input.FunctionName)
	if err != nil {
		// A throttled invoke never runs, so it records Throttles (not
		// Invocations), as real Lambda does.
		m.emitMetric(ctx, "Throttles", 1, map[string]string{"FunctionName": input.FunctionName})

		return nil, err
	}

	defer release()

	out, err := m.runInvocation(ctx, &fd, input, executedVersion)
	if err != nil {
		return nil, err
	}

	// An asynchronous (Event) invocation routes its finished outcome to the
	// function's async destinations: a failure (a handler/engine error) goes to
	// the DeadLetterConfig queue/topic and the OnFailure destination once retries
	// are exhausted; a success may go to the OnSuccess destination. Synchronous
	// invokes never touch these (the caller gets the result directly).
	if input.InvokeType == invokeTypeEvent {
		m.routeAsyncDestinations(ctx, &fd, input, executedVersion, out)
	}

	return out, nil
}

// runInvocation runs the function body and returns its InvokeOutput: the real
// FunctionEngine when one is deployed, the registered Go handler when one is
// attached, or the echo stub otherwise. It emits the invoke metrics and surfaces
// the START/END/REPORT logs; the async-destination routing sits above it in
// Invoke so both the stub/handler and engine paths funnel through one place.
func (m *Mock) runInvocation(
	ctx context.Context, fd *funcData, input driver.InvokeInput, executedVersion string,
) (*driver.InvokeOutput, error) {
	dims := map[string]string{"FunctionName": input.FunctionName}
	start := m.opts.Clock.Now()

	h := m.resolveHandler(input.FunctionName)

	if h == nil && fd.engineBacked {
		return m.invokeEngine(ctx, input, fd, dims, executedVersion, start)
	}

	if h == nil {
		// The emulator can't execute an uploaded zip (arbitrary Python/Node/
		// etc.), so with no Go handler registered we return a successful stub
		// that echoes the request payload rather than a FunctionError. This
		// lets users exercise invoke control flow (wiring, permissions,
		// event-source mappings) without a real runtime. Register a handler via
		// RegisterHandler to run real logic.
		m.emitMetric(ctx, "Invocations", 1, dims)
		m.emitMetric(ctx, "Duration", m.durationMillis(start), dims)
		tail := m.surfaceInvokeLogs(ctx, input.FunctionName, executedVersion, "", "")

		payload := input.Payload
		if len(payload) == 0 {
			payload = []byte("{}")
		}

		return &driver.InvokeOutput{
			StatusCode: 200, Payload: payload, ExecutedVersion: executedVersion, LogTail: tail,
		}, nil
	}

	payload, err := h(lifecycle.WithoutBoundary(ctx), input.Payload)
	duration := m.durationMillis(start)

	if err != nil {
		m.emitMetric(ctx, "Invocations", 1, dims)
		m.emitMetric(ctx, "Errors", 1, dims)
		m.emitMetric(ctx, "Duration", duration, dims)
		tail := m.surfaceInvokeLogs(ctx, input.FunctionName, executedVersion, "", err.Error())

		return &driver.InvokeOutput{
			StatusCode: 500, Error: err.Error(), ExecutedVersion: executedVersion, LogTail: tail,
		}, nil
	}

	m.emitMetric(ctx, "Invocations", 1, dims)
	m.emitMetric(ctx, "Duration", duration, dims)
	m.emitMetric(ctx, "ConcurrentExecutions", 1, dims)
	tail := m.surfaceInvokeLogs(ctx, input.FunctionName, executedVersion, "", "")

	return &driver.InvokeOutput{
		StatusCode: 200, Payload: payload, ExecutedVersion: executedVersion, LogTail: tail,
	}, nil
}

// durationMillis is the invocation's measured run time on the configured clock,
// in milliseconds, the value real Lambda reports as Duration.
func (m *Mock) durationMillis(start time.Time) float64 {
	return float64(m.opts.Clock.Since(start)) / float64(time.Millisecond)
}

// resolveHandler returns the Go handler registered for the function through
// RegisterHandler, or nil when it has none (a stub or engine-backed invoke).
// Handlers live beside the store, never in a stored funcData.
func (m *Mock) resolveHandler(name string) driver.HandlerFunc {
	m.handlersMu.RLock()
	defer m.handlersMu.RUnlock()

	return m.handlers[name]
}

// resolveQualifier resolves an Invoke Qualifier (empty, "$LATEST", a numeric
// published version, or an alias name) to the concrete version that should be
// reported as ExecutedVersion, matching real Lambda's alias-resolution
// semantics: an alias resolves one hop to a FunctionVersion (aliases can't
// point to other aliases); a version qualifier must name a version that was
// actually published. A weighted alias splits between its primary
// FunctionVersion and the versions in RoutingConfig.AdditionalVersionWeights;
// routingKey (the invoke payload) selects one deterministically (see
// selectAliasVersion). An unknown qualifier is a ResourceNotFoundException,
// the same error AWS returns for an alias or version that doesn't exist.
func (m *Mock) resolveQualifier(fd *funcData, qualifier string, routingKey []byte) (string, error) {
	if qualifier == "" || qualifier == latestVersion {
		return latestVersion, nil
	}

	if ad, ok := fd.aliases.Get(qualifier); ok {
		// An alias made without a version runs $LATEST.
		return cmp.Or(selectAliasVersion(&ad.alias, routingKey), latestVersion), nil
	}

	if m.versionExists(fd, qualifier) {
		return qualifier, nil
	}

	return "", m.errFunctionNotFound(fd.info.Name, qualifier)
}

// selectAliasVersion picks the concrete version a weighted alias routes an
// invocation to: the additional versions in RoutingConfig.AdditionalVersionWeights
// receive their configured fractions of traffic, the alias's primary
// FunctionVersion the remainder. The choice is deterministic in routingKey
// (the invoke payload). A given event always routes to the same version, and
// across many distinct events the split approaches the configured weights, so
// tests can assert the distribution without flakiness. An alias with no weights
// always resolves to its primary FunctionVersion.
func selectAliasVersion(a *driver.Alias, routingKey []byte) string {
	rc := a.RoutingConfig
	if rc == nil || len(rc.AdditionalVersionWeights) == 0 {
		return a.FunctionVersion
	}

	// Iterate additional versions in a stable (sorted) order so the cumulative
	// bands are reproducible; the primary version owns [sum,1).
	versions := make([]string, 0, len(rc.AdditionalVersionWeights))
	for v := range rc.AdditionalVersionWeights {
		versions = append(versions, v)
	}

	sort.Strings(versions)

	point := hashToUnitFloat(routingKey)
	cumulative := 0.0

	for _, v := range versions {
		cumulative += rc.AdditionalVersionWeights[v]
		if point < cumulative {
			return v
		}
	}

	return a.FunctionVersion
}

// hashToUnitFloat maps arbitrary bytes to a point in [0.0,1.0) via a SHA-256
// digest, giving a stable, uniformly spread value for weighted-alias routing.
func hashToUnitFloat(key []byte) float64 {
	sum := sha256.Sum256(key)
	// Divide a 64-bit prefix by 2^64 to land in [0,1).
	return float64(binary.BigEndian.Uint64(sum[:8])) / (1 << 64)
}

// InvokeExternal asynchronously invokes the function identified by its ARN with
// the given event payload. It backs cross-service event delivery (e.g. S3 ->
// Lambda notifications, DynamoDB Streams / SQS event source mappings). An
// unknown function is a no-op so a stale target never fails the caller. A
// handler that runs but raises (StatusCode 500 / a non-empty FunctionError,
// as Invoke reports it; see invoke's X-Amz-Function-Error semantics)
// is surfaced here as a genuine error, unlike Invoke itself: callers that only
// care whether delivery succeeded (S3, DynamoDB Streams) already discard
// InvokeExternal's error, while a caller that must react to handler failure
// (SQS: delete the message on success, leave it for redrive on failure) can.
//
// It is also the single choke point every such delivery path funnels through,
// so it carries the recursive-loop guard: a mapped/notified handler commonly
// writes back into its own event source (mark-processed, audit-append,
// status-bump), which re-enters here through the same synchronous call chain
// (write -> deliver -> Invoke -> handler -> write -> ...). Left unbounded that
// recurses the process into an unrecoverable "fatal error: stack overflow".
// ctx carries the re-entrant delivery depth (see internal/recursionguard);
// once it reaches recursionguard.MaxDepth, matching AWS Lambda's own
// recursive-loop detection, which stops invoking a function after ~16
// invocations within one chain of requests (see
// https://docs.aws.amazon.com/lambda/latest/dg/invocation-recursion.html),
// further delivery is dropped instead of recursing.
func (m *Mock) InvokeExternal(ctx context.Context, functionARN string, payload []byte) error {
	name := functionNameFromARN(functionARN)
	if _, ok := m.funcs.Get(name); !ok {
		return nil
	}

	depth := recursionguard.Depth(ctx)
	if depth >= recursionguard.MaxDepth {
		return nil
	}

	ctx = recursionguard.WithDepth(ctx, depth+1)

	out, err := m.Invoke(ctx, driver.InvokeInput{FunctionName: name, Payload: payload, InvokeType: "Event"})
	if err != nil {
		return err
	}

	if out != nil && out.Error != "" {
		return cerrors.Newf(cerrors.Internal, "function %s returned an error: %s", name, out.Error)
	}

	return nil
}

// FunctionExists reports whether functionARN resolves to a live function. It
// lets a cross-service caller (EventBridge's DLQ routing) distinguish a target
// that is genuinely gone from one InvokeExternal merely no-ops for by design.
// InvokeExternal itself must keep silently no-op'ing an unknown function for
// its other callers (S3 notifications, DynamoDB Streams, SQS event-source
// mappings), which rely on a stale target never failing them.
func (m *Mock) FunctionExists(_ context.Context, functionARN string) bool {
	_, ok := m.funcs.Get(functionNameFromARN(functionARN))

	return ok
}

// functionNameFromARN extracts the function name from a Lambda ARN
// (arn:aws:lambda:region:account:function:name[:qualifier]); a bare name is
// returned unchanged.
func functionNameFromARN(arn string) string {
	const marker = ":function:"

	i := strings.Index(arn, marker)
	if i < 0 {
		return arn
	}

	name := arn[i+len(marker):]
	if j := strings.IndexByte(name, ':'); j >= 0 { // strip a version/alias qualifier
		name = name[:j]
	}

	return name
}

// invokeEngine runs a function whose code was deployed to the configured
// FunctionEngine and records the same metrics as a real handler invocation. fd
// is the invocation's copy of the function; the deployment it runs is pinned
// for the call (see pinDeployment). A handler that raised is reported via
// out.Error (HTTP stays 200), matching real Lambda's X-Amz-Function-Error
// semantics.
func (m *Mock) invokeEngine(
	ctx context.Context, input driver.InvokeInput, fd *funcData, dims map[string]string,
	executedVersion string, start time.Time,
) (*driver.InvokeOutput, error) {
	engineKey, err := m.pinDeployment(fd, executedVersion)
	if err != nil {
		return nil, err
	}

	defer m.pins.unpin(engineKey)

	out, err := funcengine.Invoke(ctx, m.opts.FunctionEngine, engineKey, input.Payload)
	duration := m.durationMillis(start)

	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "invoke function %s: %v", input.FunctionName, err)
	}

	out.ExecutedVersion = executedVersion

	m.emitMetric(ctx, "Invocations", 1, dims)

	if out.Error != "" {
		m.emitMetric(ctx, "Errors", 1, dims)
		m.emitMetric(ctx, "Duration", duration, dims)
		out.LogTail = m.surfaceInvokeLogs(ctx, input.FunctionName, executedVersion, out.Logs, out.Error)

		return out, nil
	}

	m.emitMetric(ctx, "Duration", duration, dims)
	m.emitMetric(ctx, "ConcurrentExecutions", 1, dims)
	out.LogTail = m.surfaceInvokeLogs(ctx, input.FunctionName, executedVersion, out.Logs, "")

	return out, nil
}

//cloudemu:nointercept installs a Go handler for library users; no AWS operation
func (m *Mock) RegisterHandler(name string, handler driver.HandlerFunc) {
	m.handlersMu.Lock()
	m.handlers[name] = handler
	m.handlersMu.Unlock()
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

	if cfg.Role != "" {
		info.Role = cfg.Role
	}

	if cfg.Description != "" {
		info.Description = cfg.Description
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

func cloneVPCConfig(v *driver.VPCConfig) *driver.VPCConfig {
	if v == nil {
		return nil
	}

	out := &driver.VPCConfig{VpcID: v.VpcID}
	out.SubnetIDs = append([]string(nil), v.SubnetIDs...)
	out.SecurityGroupIDs = append([]string(nil), v.SecurityGroupIDs...)

	return out
}

func cloneDeadLetterConfig(d *driver.DeadLetterConfig) *driver.DeadLetterConfig {
	if d == nil {
		return nil
	}

	out := *d

	return &out
}

func cloneTracingConfig(t *driver.TracingConfig) *driver.TracingConfig {
	if t == nil {
		return nil
	}

	out := *t

	return &out
}

func cloneArchitectures(a []string) []string {
	if a == nil {
		return nil
	}

	return append([]string(nil), a...)
}

func cloneEphemeralStorage(e *driver.EphemeralStorage) *driver.EphemeralStorage {
	if e == nil {
		return nil
	}

	out := *e

	return &out
}

func cloneLayers(l []driver.FunctionLayer) []driver.FunctionLayer {
	if l == nil {
		return nil
	}

	return append([]driver.FunctionLayer(nil), l...)
}

// tracingConfigOrDefault returns a copy of t, or the AWS default
// {Mode: "PassThrough"} when the client supplied no tracing configuration.
func tracingConfigOrDefault(t *driver.TracingConfig) *driver.TracingConfig {
	if t == nil || t.Mode == "" {
		return &driver.TracingConfig{Mode: tracingModePassThrough}
	}

	return cloneTracingConfig(t)
}

// codeHash returns the base64-encoded SHA-256 of the deployment package, the
// same CodeSha256 shape real Lambda returns and Terraform compares against its
// locally computed source_code_hash.
func codeHash(code []byte) string {
	hash := sha256.Sum256(code)

	return base64.StdEncoding.EncodeToString(hash[:])
}

// newRevisionID mints a random UUID-shaped revision identifier. Lambda changes
// the RevisionId on every configuration or code mutation.
func newRevisionID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand failure is not expected; fall back to a zero-value UUID so
		// callers still get a well-formed (if non-unique) revision id.
		return "00000000-0000-4000-8000-000000000000"
	}

	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10

	h := hex.EncodeToString(b[:])

	return fmt.Sprintf("%s-%s-%s-%s-%s", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32])
}
