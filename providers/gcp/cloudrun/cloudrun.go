// Package cloudrun provides an in-memory backend for GCP Cloud Run Jobs
// (run-to-completion). It satisfies services/cloudrun/driver.CloudRun so the
// Cloud Run Admin API v2 wire handler (server/gcp/cloudrun) serves real
// google.cloud.run.v2 clients against it.
//
// A job stores a container template; RunJob creates an Execution and runs the
// template's containers. When a config.ContainerEngine is wired, RunJob runs
// the containers for real (RunToCompletion) and reflects their true exit codes
// and captured output into the execution; without an engine the execution is a
// synthetic success, keeping the emulator in-memory and dependency-free.
package cloudrun

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

// Compile-time check that Mock implements driver.CloudRun.
var _ driver.CloudRun = (*Mock)(nil)

const (
	launchStageGA    = "GA"
	condReady        = "Ready"
	condCompleted    = "Completed"
	stateSucceeded   = "CONDITION_SUCCEEDED"
	stateFailed      = "CONDITION_FAILED"
	taskSucceeded    = "Succeeded"
	taskFailed       = "Failed"
	defaultTaskCount = 1
	execSuffixBytes  = 4 // 8 hex chars, matching Cloud Run's execution id suffix
	generatedIDBytes = 8 // 16 hex chars: random enough to be unique
)

// Mock is an in-memory Cloud Run Jobs backend.
type Mock struct {
	mu         sync.Mutex
	jobs       *memstore.Store[*driver.Job]
	executions *memstore.Store[*driver.Execution]
	services   *memstore.Store[*driver.Service]
	revisions  *memstore.Store[*driver.Revision]
	// engineHandles maps a job key to the ContainerEngine handles its executions
	// started. A present, non-empty entry is the engine-backed marker DeleteJob
	// consults to tear down real containers; an absent entry means the job's
	// executions were synthetic (no engine wired).
	engineHandles *memstore.Store[[]string]
	// handlersMu guards handlers, the Go handlers standing in for container
	// images, each registered under a bare service id (that id in every project
	// and location) or a service key (see Invoke/RegisterHandler).
	handlersMu sync.RWMutex
	handlers   map[string]driver.HandlerFunc
	opts       *config.Options
	// secrets resolves secret env refs for engine-backed executions; nil
	// leaves them empty.
	secrets SecretSource
	// functions runs function-backed services; nil leaves them on the stub.
	functions FunctionInvoker
	// projectNumber looks up a project's number; nil knows none.
	projectNumber func(project string) string
}

// New creates a Cloud Run mock with the given options. opts.ContainerEngine,
// when set, backs job executions with real containers.
func New(opts *config.Options) *Mock {
	return &Mock{
		jobs:          memstore.New[*driver.Job](),
		executions:    memstore.New[*driver.Execution](),
		services:      memstore.New[*driver.Service](),
		revisions:     memstore.New[*driver.Revision](),
		engineHandles: memstore.New[[]string](),
		handlers:      make(map[string]driver.HandlerFunc),
		opts:          opts,
	}
}

// CreateJob stores a job spec without running it. A config without a name gets
// a generated one.
//
//nolint:gocritic // hugeParam: cfg is passed by value to satisfy the CloudRun driver interface.
func (m *Mock) CreateJob(ctx context.Context, cfg driver.JobConfig) (*driver.Job, error) {
	ref := m.newRef(ctx, cfg.Name, cfg.Project, cfg.Location)
	if ref.id == "" {
		ref.id = generatedID("job")
	}

	name := ref.id

	if err := validateJobID(name); err != nil {
		return nil, err
	}

	if err := checkJobEnums(&cfg); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.createJobLocked(ref, &cfg)
}

func (m *Mock) createJobLocked(ref resourceRef, cfg *driver.JobConfig) (*driver.Job, error) {
	cfg.Containers = configContainers(cfg.Containers)

	if err := validateJobConfig(cfg); err != nil {
		return nil, err
	}

	if err := validateJobMetadata(cfg, &driver.Job{}); err != nil {
		return nil, err
	}

	taskCount := cfg.TaskCount
	if taskCount <= 0 {
		taskCount = defaultTaskCount
	}

	applyJobDefaults(cfg)

	if m.jobs.Has(ref.key()) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "Resource '%s' already exists.", ref.id)
	}

	now := m.opts.Clock.Now()
	job := &driver.Job{
		Name:                 ref.id,
		Location:             ref.location,
		LocationDefaulted:    parseRef(cfg.Name, "", cfg.Location).location == "",
		Project:              ref.project,
		UID:                  idgen.UUID(),
		Generation:           1,
		ObservedGeneration:   1,
		CreateTime:           now,
		UpdateTime:           now,
		LaunchStage:          orDefault(cfg.LaunchStage, launchStageGA),
		TaskCount:            taskCount,
		Parallelism:          cfg.Parallelism,
		MaxRetries:           cfg.MaxRetries,
		Timeout:              cfg.Timeout,
		ServiceAccount:       cfg.ServiceAccount,
		ExecutionEnvironment: cfg.ExecutionEnvironment,
		VPCAccess:            cloneVPCAccess(cfg.VPCAccess),
		Containers:           cloneContainers(cfg.Containers),
		Labels:               cloneMap(cfg.Labels),
		Annotations:          cloneMap(cfg.Annotations),
		Settings:             cloneJobSettings(cfg.Settings),
		ExecutionTemplate:    cloneExecutionSettings(cfg.ExecutionTemplate),
		Task:                 cloneTaskSettings(cfg.Task),
		Conditions:           []driver.Condition{{Type: condReady, State: stateSucceeded}},
		TerminalCondition:    &driver.Condition{Type: condReady, State: stateSucceeded},
		Etag:                 newEtag(now, 1),
	}

	if !cfg.ValidateOnly {
		m.jobs.Set(jobKey(job), job)
	}

	return cloneJob(job), nil
}

// UpdateJob applies an in-place update to an existing job, bumping its
// generation, and returns the mutated job.
//
//nolint:gocritic // hugeParam: cfg is passed by value to satisfy the CloudRun driver interface.
func (m *Mock) UpdateJob(ctx context.Context, cfg driver.JobConfig) (*driver.Job, error) {
	name := lastSegment(cfg.Name)
	if name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "job name is required")
	}

	if err := checkJobEnums(&cfg); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	job, ok := m.jobs.Get(m.resolve(ctx, m.jobs.Keys(), parseRef(cfg.Name, cfg.Project, cfg.Location)))
	if !ok {
		if cfg.AllowMissing {
			if err := validateJobID(name); err != nil {
				return nil, err
			}

			return m.createJobLocked(m.newRef(ctx, cfg.Name, cfg.Project, cfg.Location), &cfg)
		}

		return nil, notFound("job", name)
	}

	if err := checkEtag(cfg.Etag, job.Etag); err != nil {
		return nil, err
	}

	return m.updateJobLocked(job, &cfg)
}

// updateJobLocked applies cfg to a copy of stored, so a rejected or
// validate-only update persists nothing.
func (m *Mock) updateJobLocked(stored *driver.Job, cfg *driver.JobConfig) (*driver.Job, error) {
	applyJobDefaults(cfg)
	cfg.Containers = configContainers(cfg.Containers)

	if err := validateJobConfig(cfg); err != nil {
		return nil, err
	}

	if err := validateJobMetadata(cfg, stored); err != nil {
		return nil, err
	}

	taskCount := cfg.TaskCount
	if taskCount <= 0 {
		taskCount = defaultTaskCount
	}

	job := cloneJob(stored)

	now := m.opts.Clock.Now()
	job.Generation++
	job.ObservedGeneration = job.Generation
	job.UpdateTime = now
	job.LaunchStage = orDefault(cfg.LaunchStage, launchStageGA)
	job.TaskCount = taskCount
	job.Parallelism = cfg.Parallelism
	job.MaxRetries = cfg.MaxRetries
	job.Timeout = cfg.Timeout
	job.ServiceAccount = cfg.ServiceAccount
	job.ExecutionEnvironment = cfg.ExecutionEnvironment
	job.VPCAccess = cloneVPCAccess(cfg.VPCAccess)
	job.Containers = cloneContainers(cfg.Containers)
	job.Labels = cloneMap(cfg.Labels)
	job.Annotations = cloneMap(cfg.Annotations)
	job.Settings = cloneJobSettings(cfg.Settings)
	job.ExecutionTemplate = cloneExecutionSettings(cfg.ExecutionTemplate)
	job.Task = cloneTaskSettings(cfg.Task)
	job.Etag = newEtag(now, job.Generation)

	if !cfg.ValidateOnly {
		m.jobs.Set(jobKey(job), job)
	}

	return cloneJob(job), nil
}

// ListExecutions returns every stored execution of the named job.
// A "-" segment in place of the location or job name lists across that scope.
func (m *Mock) ListExecutions(ctx context.Context, jobName string) ([]driver.Execution, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.listExecutionsLocked(ctx, parseRef(jobName, "", ""))
}

func (m *Mock) listExecutionsLocked(ctx context.Context, job resourceRef) ([]driver.Execution, error) {
	return listChildren(ctx, m, "job", m.jobs, job, m.executions, executionJobKey, cloneExecution)
}

// GetJob returns a job by id or fully qualified name.
func (m *Mock) GetJob(ctx context.Context, name string) (*driver.Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	job, _, ok := find(ctx, m, m.jobs, name)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "job %q not found", lastSegment(name))
	}

	return cloneJob(job), nil
}

// ListPageSize returns the page size of a list call, the default for 0.
func (*Mock) ListPageSize(requested int) (int, error) {
	if requested < 0 {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "page_size: must not be negative, got %d.", requested)
	}

	if requested == 0 {
		return defaultPageSize, nil
	}

	return requested, nil
}

// OperationFilter reads the filter of an operations list call. The API supports
// only done:true and done:false.
func (*Mock) OperationFilter(filter string) (*bool, error) {
	var done bool

	switch strings.TrimSpace(filter) {
	case "":
		return nil, nil //nolint:nilnil // no filter is a valid result, not a failure.
	case "done:true":
		done = true
	case "done:false":
	default:
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"filter: %q is not supported; use \"done:true\" or \"done:false\".", filter)
	}

	return &done, nil
}

// ListJobs returns every stored job.
func (m *Mock) ListJobs(_ context.Context) ([]driver.Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	jobs := m.jobs.SortedValues()
	out := make([]driver.Job, 0, len(jobs))

	for _, j := range jobs {
		out = append(out, *cloneJob(j))
	}

	return out, nil
}

// DeleteJob removes a job, its executions, and stops any real containers those
// executions started on a configured ContainerEngine.
func (m *Mock) DeleteJob(ctx context.Context, name string) error {
	_, err := m.DeleteJobWithOptions(ctx, name, driver.DeleteOptions{})

	return err
}

// DeleteJobWithOptions is DeleteJob with an etag precondition and validateOnly.
func (m *Mock) DeleteJobWithOptions(
	ctx context.Context, name string, opts driver.DeleteOptions,
) (*driver.Job, error) {
	id := lastSegment(name)

	m.mu.Lock()

	job, key, ok := find(ctx, m, m.jobs, name)
	if !ok {
		m.mu.Unlock()

		return nil, notFound("job", id)
	}

	if err := checkEtag(opts.Etag, job.Etag); err != nil {
		m.mu.Unlock()

		return nil, err
	}

	removed := cloneJob(job)

	if opts.ValidateOnly {
		m.mu.Unlock()

		return removed, nil
	}

	removed.DeleteTime, removed.ExpireTime = m.deletionTimes()
	handles, _ := m.engineHandles.Get(key)

	m.jobs.Delete(key)
	m.engineHandles.Delete(key)

	for _, exec := range m.executions.All() {
		if executionJobKey(exec) == key {
			m.executions.Delete(executionKey(exec))
		}
	}

	m.mu.Unlock()

	m.stopHandles(ctx, handles)

	return removed, nil
}

// deletedRetention is how long after a delete the resource is reported to be gone
// for good. Cloud Run documents no period; this is the one google.aip.dev/164
// recommends for soft-deleted resources.
const deletedRetention = 30 * 24 * time.Hour

// deletionTimes returns the deleteTime and expireTime of a resource deleted now.
func (m *Mock) deletionTimes() (deleted, expires time.Time) {
	now := m.opts.Clock.Now()

	return now, now.Add(deletedRetention)
}

// GetExecution returns an execution by id or fully qualified name.
func (m *Mock) GetExecution(ctx context.Context, name string) (*driver.Execution, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	exec, _, ok := find(ctx, m, m.executions, name)
	if !ok || !parentMatchesName(name, parentKindJobs, exec.JobName) {
		return nil, cerrors.Newf(cerrors.NotFound, "execution %q not found", lastSegment(name))
	}

	return cloneExecution(exec), nil
}

// lastSegment returns the trailing path segment of a resource name, so callers
// may pass either a bare id or a projects/…/jobs/{id} resource name.
func lastSegment(name string) string {
	if i := strings.LastIndex(name, "/"); i >= 0 {
		return name[i+1:]
	}

	return name
}

// newID returns a random lowercase-hex identifier of n bytes.
func newID(n int) string {
	b := make([]byte, n)
	// A read error leaves b zeroed, which still encodes to a valid (all-zero)
	// hex id, good enough for an in-memory emulator that never returns error here.
	_, _ = rand.Read(b)

	return hex.EncodeToString(b)
}

// generatedID returns a unique id for a service or job created without one.
func generatedID(kind string) string { return kind + "-" + newID(generatedIDBytes) }

func cloneContainers(in []driver.Container) []driver.Container {
	if in == nil {
		return nil
	}

	out := make([]driver.Container, len(in))
	for i := range in {
		out[i] = driver.Container{
			Name:      in[i].Name,
			Image:     in[i].Image,
			Command:   append([]string(nil), in[i].Command...),
			Args:      append([]string(nil), in[i].Args...),
			Env:       append([]driver.EnvVar(nil), in[i].Env...),
			Ports:     append([]driver.ContainerPort(nil), in[i].Ports...),
			Resources: cloneResources(in[i].Resources),

			WorkingDir:      in[i].WorkingDir,
			VolumeMounts:    append([]driver.VolumeMount(nil), in[i].VolumeMounts...),
			StartupProbe:    cloneProbe(in[i].StartupProbe),
			LivenessProbe:   cloneProbe(in[i].LivenessProbe),
			ReadinessProbe:  cloneProbe(in[i].ReadinessProbe),
			DependsOn:       append([]string(nil), in[i].DependsOn...),
			BaseImageURI:    in[i].BaseImageURI,
			SandboxLauncher: clonePtr(in[i].SandboxLauncher),
			SourceCode:      clonePtr(in[i].SourceCode),
		}
	}

	return out
}

// configContainers copies the containers of a config, filling in the port number
// of a container port that has none and what the probes leave out.
func configContainers(in []driver.Container) []driver.Container {
	out := cloneContainers(in)

	for i := range out {
		for j := range out[i].Ports {
			if p := &out[i].Ports[j]; p.Unset {
				p.ContainerPort, p.Unset = defaultPort, false
			}
		}

		applyProbeDefaults(&out[i])
	}

	return out
}

// cloneResources deep-copies a container's resource requirements, or nil.
func cloneResources(in *driver.ResourceRequirements) *driver.ResourceRequirements {
	if in == nil {
		return nil
	}

	out := &driver.ResourceRequirements{Limits: cloneMap(in.Limits)}

	if in.CPUIdle != nil {
		v := *in.CPUIdle
		out.CPUIdle = &v
	}

	if in.StartupCPUBoost != nil {
		v := *in.StartupCPUBoost
		out.StartupCPUBoost = &v
	}

	return out
}

func cloneMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}

	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}

	return out
}

func cloneJob(j *driver.Job) *driver.Job {
	cp := *j
	cp.Containers = cloneContainers(j.Containers)
	cp.Labels = cloneMap(j.Labels)
	cp.Annotations = cloneMap(j.Annotations)
	cp.Conditions = append([]driver.Condition(nil), j.Conditions...)
	cp.VPCAccess = cloneVPCAccess(j.VPCAccess)
	cp.Settings = cloneJobSettings(j.Settings)
	cp.ExecutionTemplate = cloneExecutionSettings(j.ExecutionTemplate)
	cp.Task = cloneTaskSettings(j.Task)

	if j.TerminalCondition != nil {
		tc := *j.TerminalCondition
		cp.TerminalCondition = &tc
	}

	if j.LatestCreatedExecution != nil {
		ref := *j.LatestCreatedExecution
		cp.LatestCreatedExecution = &ref
	}

	return &cp
}

// cloneVPCAccess deep-copies a VPC access config, or returns nil.
func cloneVPCAccess(in *driver.VpcAccess) *driver.VpcAccess {
	if in == nil {
		return nil
	}

	out := &driver.VpcAccess{Connector: in.Connector, Egress: in.Egress}
	for _, ni := range in.NetworkInterfaces {
		out.NetworkInterfaces = append(out.NetworkInterfaces, driver.VpcNetworkInterface{
			Network:    ni.Network,
			Subnetwork: ni.Subnetwork,
			Tags:       append([]string(nil), ni.Tags...),
		})
	}

	return out
}

// newEtag returns a stable, opaque etag for a resource state.
func newEtag(t time.Time, generation int64) string {
	return `"` + strconv.FormatInt(t.UnixNano(), 36) + "-" + strconv.FormatInt(generation, 10) + `"`
}

func cloneExecution(e *driver.Execution) *driver.Execution {
	cp := *e
	cp.Containers = cloneContainers(e.Containers)
	cp.Conditions = append([]driver.Condition(nil), e.Conditions...)
	cp.VPCAccess = cloneVPCAccess(e.VPCAccess)
	cp.Settings = cloneExecutionSettings(e.Settings)
	cp.Task = cloneTaskSettings(e.Task)
	cp.Tasks = make([]driver.Task, len(e.Tasks))

	for i := range e.Tasks {
		cp.Tasks[i] = e.Tasks[i]
		cp.Tasks[i].Containers = append([]driver.ContainerStatus(nil), e.Tasks[i].Containers...)
	}

	return &cp
}

// resourceRef addresses a job, execution, service or revision. An empty project
// or location was left out by the caller.
type resourceRef struct {
	project, location, id string
}

// parseRef reads a bare id or a projects/{p}/locations/{l}/.../{id} name. A
// name that carries its own scope wins over the given project and location.
func parseRef(name, project, location string) resourceRef {
	const projectAt, locationAt, minParts = 1, 3, 5

	parts := strings.Split(name, "/")
	if len(parts) > minParts && parts[0] == projectsSegment && parts[2] == locationsSegment {
		project, location = parts[projectAt], parts[locationAt]
	}

	return resourceRef{project: project, location: location, id: parts[len(parts)-1]}
}

// key is the store key of a resource: its ids are unique per project and
// location, as real Cloud Run resource names are.
func (r resourceRef) key() string { return r.project + "/" + r.location + "/" + r.id }

// newRef is parseRef for a resource about to be created: a missing project is
// the caller's and a missing location is the default region.
func (m *Mock) newRef(ctx context.Context, name, project, location string) resourceRef {
	ref := parseRef(name, project, location)
	if ref.project == "" {
		ref.project = projectctx.ProjectOr(ctx, m.opts.ProjectID)
	}

	ref.location = regionOrDefault(ref.location)

	return ref
}

// addresses reports whether r, whose project and location may be empty, names
// the resource at.
func (r resourceRef) addresses(at resourceRef) bool {
	return at.id == r.id && (r.project == "" || at.project == r.project) &&
		(r.location == "" || at.location == r.location)
}

// bareIDRank orders the resources a bare id matches: the default project counts
// more than the default region.
func (m *Mock) bareIDRank(at resourceRef) int {
	const projectRank, regionRank = 2, 1

	rank := 0
	if at.project == m.opts.ProjectID {
		rank += projectRank
	}

	if at.location == regionOrDefault("") {
		rank += regionRank
	}

	return rank
}

// resolve finds the key among keys that ref addresses, or the key a new
// resource of that name would get when there is none. A full name matches
// exactly. A bare id, from the Go API or a request that names no region,
// matches within the context's project when it carries one. Among several it
// prefers the default project, then the default region, then the first by name.
func (m *Mock) resolve(ctx context.Context, keys []string, ref resourceRef) string {
	if ref.project == "" {
		ref.project, _ = projectctx.Lookup(ctx)
	}

	if ref.project != "" && ref.location != "" {
		return ref.key()
	}

	slices.Sort(keys)

	best, bestRank := "", -1

	for _, key := range keys {
		at := splitKey(key)
		if !ref.addresses(at) {
			continue
		}

		if rank := m.bareIDRank(at); rank > bestRank {
			best, bestRank = key, rank
		}
	}

	if best == "" {
		return m.newRef(ctx, ref.id, ref.project, ref.location).key()
	}

	return best
}

// find returns the stored resource name addresses (see resolve) and its key.
func find[V any](ctx context.Context, m *Mock, store *memstore.Store[V], name string) (v V, key string, ok bool) {
	key = m.resolve(ctx, store.Keys(), parseRef(name, "", ""))
	v, ok = store.Get(key)

	return v, key, ok
}

func splitKey(key string) resourceRef {
	project, rest, _ := strings.Cut(key, "/")
	location, id, _ := strings.Cut(rest, "/")

	return resourceRef{project: project, location: location, id: id}
}

// The keys of a stored resource, and of the parent an execution or revision
// belongs to.
func jobKey(j *driver.Job) string { return resourceRef{j.Project, j.Location, j.Name}.key() }

func serviceKey(s *driver.Service) string { return resourceRef{s.Project, s.Location, s.Name}.key() }

func executionKey(e *driver.Execution) string {
	return resourceRef{e.Project, e.Location, e.Name}.key()
}

func executionJobKey(e *driver.Execution) string {
	return resourceRef{e.Project, e.Location, e.JobName}.key()
}

func revisionKey(r *driver.Revision) string { return resourceRef{r.Project, r.Location, r.Name}.key() }

func revisionServiceKey(r *driver.Revision) string {
	return resourceRef{r.Project, r.Location, r.Service}.key()
}

const (
	wildcardID         = "-"
	parentKindJobs     = "jobs"
	parentKindServices = "services"
	projectsSegment    = "projects"
	locationsSegment   = "locations"
)

// parentMatchesName reports whether a full child resource name carries a
// parent id matching actualParent. Bare ids carry no parent segment, so they
// match unconditionally.
func parentMatchesName(name, parentKind, actualParent string) bool {
	parent := parseParentSegment(name, parentKind)

	return parent == "" || parent == actualParent
}

// parseParentSegment returns the parent resource id ({job} or {service}) from a
// full child resource name of shape
// projects/{p}/locations/{l}/{parentKind}/{parent}/{childKind}/{id}, or "".
func parseParentSegment(name, parentKind string) string {
	const (
		parentKindAt = 4
		parentIDAt   = 5
		minParts     = 8
	)

	parts := strings.Split(name, "/")
	if len(parts) >= minParts && parts[0] == projectsSegment && parts[2] == locationsSegment && parts[parentKindAt] == parentKind {
		return parts[parentIDAt]
	}

	return ""
}

func segMatches(have, want string) bool {
	return want == "" || want == wildcardID || have == want
}

func parentMatches(child, want resourceRef) bool {
	return segMatches(child.project, want.project) &&
		segMatches(child.location, want.location) &&
		segMatches(child.id, want.id)
}

// listChildren lists copies of the children of the parent want addresses. A "-"
// for the parent id or location lists across that scope; a named parent that
// does not exist is NotFound.
func listChildren[P, C any](
	ctx context.Context, m *Mock, kind string, parents *memstore.Store[*P], want resourceRef,
	children *memstore.Store[*C], parentOf func(*C) string, clone func(*C) *C,
) ([]C, error) {
	if want.id != wildcardID && want.location != wildcardID {
		key := m.resolve(ctx, parents.Keys(), want)
		if !parents.Has(key) {
			return nil, notFound(kind, want.id)
		}

		want = splitKey(key)
	}

	if want.project == "" {
		want.project, _ = projectctx.Lookup(ctx)
	}

	out := make([]C, 0)

	for _, c := range children.SortedValues() {
		if parentMatches(splitKey(parentOf(c)), want) {
			out = append(out, *clone(c))
		}
	}

	return out, nil
}
