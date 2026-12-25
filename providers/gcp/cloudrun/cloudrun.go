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

// CreateJob stores a job spec without running it.
//
//nolint:gocritic // hugeParam: cfg is passed by value to satisfy the CloudRun driver interface.
func (m *Mock) CreateJob(ctx context.Context, cfg driver.JobConfig) (*driver.Job, error) {
	ref := m.newRef(ctx, cfg.Name, cfg.Project, cfg.Location)
	name := ref.id

	if name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "job name is required")
	}

	if err := validateJobID(name); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.createJobLocked(ref, &cfg)
}

func (m *Mock) createJobLocked(ref resourceRef, cfg *driver.JobConfig) (*driver.Job, error) {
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
		LaunchStage:          launchStageGA,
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

	taskCount := cfg.TaskCount
	if taskCount <= 0 {
		taskCount = defaultTaskCount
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

	applyJobDefaults(&cfg)

	if err := validateJobConfig(&cfg); err != nil {
		return nil, err
	}

	if err := validateJobMetadata(&cfg, job); err != nil {
		return nil, err
	}

	// Work on a copy so a validate-only update persists nothing.
	job = cloneJob(job)

	now := m.opts.Clock.Now()
	job.Generation++
	job.ObservedGeneration = job.Generation
	job.UpdateTime = now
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

	ref := parseRef(jobName, "", "")
	if ref.id == wildcardID || ref.location == wildcardID {
		if ref.project == "" {
			ref.project, _ = projectctx.Lookup(ctx)
		}

		return collectMatching(m.executions.SortedValues(), ref, executionJobKey, cloneExecution), nil
	}

	_, key, ok := find(ctx, m, m.jobs, jobName)
	if !ok {
		return nil, notFound("job", lastSegment(jobName))
	}

	return collectByParent(m.executions.SortedValues(), key, executionJobKey, cloneExecution), nil
}

// collectByParent returns clones of every value whose parent key matches.
func collectByParent[T any](values []*T, parent string, parentOf func(*T) string, clone func(*T) *T) []T {
	out := make([]T, 0, len(values))

	for _, v := range values {
		if parentOf(v) == parent {
			out = append(out, *clone(v))
		}
	}

	return out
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
		}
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
	cp.Tasks = make([]driver.Task, len(e.Tasks))

	for i := range e.Tasks {
		cp.Tasks[i] = e.Tasks[i]
		cp.Tasks[i].Containers = append([]driver.ContainerStatus(nil), e.Tasks[i].Containers...)
	}

	return &cp
}
