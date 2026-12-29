// Package driver defines the minimal interface an in-memory GCP Cloud Run
// backend must implement. Cloud Run is GCP-only, so there is a single provider
// implementation (providers/gcp/cloudrun) rather than the usual three; the
// interface still lives here so the wire handler (server/gcp/cloudrun) depends
// on an abstraction rather than the concrete mock.
//
// Scope covers both Cloud Run surfaces: Jobs (run-to-completion workloads;
// a Job stores a container template; running it creates an Execution whose
// tasks run the template's containers to completion) and Services (HTTP
// ingress workloads; a Service stores a revision template; creating or
// updating it materializes a Revision and serves traffic at a stable URL).
package driver

import (
	"context"
	"time"
)

// DeleteOptions carries the delete request's concurrency and dry-run controls.
type DeleteOptions struct {
	Etag         string // when set it must match the stored etag, else the error is cerrors.Aborted
	ValidateOnly bool
}

// CloudRun is the control-plane surface for Cloud Run Jobs and Services.
//
//cloudemu:primary
type CloudRun interface {
	// CreateJob stores a job spec. It does not run anything; RunJob does.
	CreateJob(ctx context.Context, cfg JobConfig) (*Job, error)

	// GetJob returns a job by name. name may be the bare job id or a fully
	// qualified projects/…/jobs/{id} resource name.
	GetJob(ctx context.Context, name string) (*Job, error)

	// ListJobs returns every stored job.
	ListJobs(ctx context.Context) ([]Job, error)

	// UpdateJob applies an in-place update to an existing job, bumping its
	// generation, and returns the mutated job.
	UpdateJob(ctx context.Context, cfg JobConfig) (*Job, error)

	// DeleteJob removes a job and stops any container workloads its executions
	// started on a configured ContainerEngine.
	DeleteJob(ctx context.Context, name string) error

	// DeleteJobWithOptions is DeleteJob with an etag precondition and
	// validateOnly, returning the job as it was.
	DeleteJobWithOptions(ctx context.Context, name string, opts DeleteOptions) (*Job, error)

	// RunJob creates and runs one Execution of the named job, blocking until
	// its tasks complete, and returns the finished Execution.
	RunJob(ctx context.Context, name string) (*Execution, error)

	// RunJobWithOptions is RunJob with the per-run overrides (task count,
	// timeout, container args/env) and validateOnly that jobs:run accepts.
	// With ValidateOnly it returns the execution that would be created and
	// stores nothing.
	RunJobWithOptions(ctx context.Context, name string, opts RunOptions) (*Execution, error)

	// CancelExecution cancels the tasks of the named execution that have not
	// finished and returns the execution.
	CancelExecution(ctx context.Context, name string) (*Execution, error)

	// DeleteExecution removes an execution and returns the removed value.
	DeleteExecution(ctx context.Context, name string) (*Execution, error)

	// ListTasks returns the tasks of the named execution.
	ListTasks(ctx context.Context, executionName string) ([]Task, error)

	// GetExecutionTask returns a task of the execution.
	GetExecutionTask(ctx context.Context, execution, name string) (*Task, error)
	// FindServiceByHost returns the service whose URL has that host.
	FindServiceByHost(ctx context.Context, host string) (*Service, error)

	// GetTask returns a task by name (bare task id {execution}-{index} or a
	// fully qualified …/tasks/{id} resource name).
	GetTask(ctx context.Context, name string) (*Task, error)

	// GetExecution returns an execution by name (bare execution id or a fully
	// qualified …/executions/{id} resource name).
	GetExecution(ctx context.Context, name string) (*Execution, error)

	// ListExecutions returns every stored execution of the named job.
	ListExecutions(ctx context.Context, jobName string) ([]Execution, error)

	// CreateService stores a service spec and materializes its first Revision,
	// returning the reconciled service serving traffic at a stable URL.
	CreateService(ctx context.Context, cfg ServiceConfig) (*Service, error)

	// GetService returns a service by name (bare service id or a fully
	// qualified projects/…/services/{id} resource name).
	GetService(ctx context.Context, name string) (*Service, error)

	// ListServices returns every stored service.
	ListServices(ctx context.Context) ([]Service, error)

	// UpdateService applies an in-place update, materializing a new Revision
	// and bumping the service generation, and returns the reconciled service.
	UpdateService(ctx context.Context, cfg ServiceConfig) (*Service, error)

	// DeleteService removes a service and its revisions.
	DeleteService(ctx context.Context, name string) error

	// DeleteServiceWithOptions is DeleteService with an etag precondition and
	// validateOnly, returning the service as it was.
	DeleteServiceWithOptions(ctx context.Context, name string, opts DeleteOptions) (*Service, error)

	// ListRevisions returns every stored revision of the named service.
	ListRevisions(ctx context.Context, serviceName string) ([]Revision, error)

	// GetRevision returns a revision by name (bare revision id or a fully
	// qualified …/revisions/{id} resource name).
	GetRevision(ctx context.Context, name string) (*Revision, error)

	// DeleteRevision removes a single revision of a service.
	DeleteRevision(ctx context.Context, name string) error

	// DeleteRevisionWithOptions is DeleteRevision with an etag precondition and
	// validateOnly. It returns the revision it deleted.
	DeleteRevisionWithOptions(ctx context.Context, name string, opts DeleteOptions) (*Revision, error)

	// Invoke executes the named service (bare id or fully qualified name)
	// against req and returns its HTTP response. Cloud Run services run
	// container images, which CloudEmu has no runtime for, so Invoke runs the
	// Go handler registered via RegisterHandler when one is present; otherwise
	// it returns a successful canned/echo stub response, mirroring how the
	// Cloud Functions and Lambda mocks answer an Invoke with no registered
	// handler.
	Invoke(ctx context.Context, name string, req InvokeRequest) (*InvokeResponse, error)

	// RegisterHandler plugs a Go handler in for the named service (bare id),
	// standing in for its container image so Invoke actually runs code instead
	// of returning the echo stub. Registering nil clears a previously
	// registered handler.
	RegisterHandler(name string, handler HandlerFunc)

	// OwnsJob and OwnsService report whether the project and location hold the
	// named job or service. The server routes the v1 jobs and services paths,
	// shared with Cloud Scheduler and Dataproc Metastore, by them.
	OwnsJob(project, location, id string) bool
	OwnsService(project, location, id string) bool
}

// OperationService is the Service of a Cloud Run operation record.
const OperationService = "run"

// AnnotationFunctionID marks a service that backs a 2nd gen Cloud Function and
// names that function. An invoke of such a service runs the function.
const AnnotationFunctionID = "cloudfunctions.googleapis.com/function-id"

// HandlerFunc is a Go handler standing in for a Cloud Run service's container
// image. Cloud Run is HTTP request/response, not an event/payload contract
// like Lambda or Cloud Functions, so the handler receives the inbound HTTP
// request shape and returns the HTTP response shape directly.
type HandlerFunc func(ctx context.Context, req InvokeRequest) (InvokeResponse, error)

// InvokeRequest is the portable, transport-neutral shape of the HTTP request
// delivered to a Cloud Run service. Headers uses canonical HTTP header casing
// (as produced by Go's net/http.Header) since the wire handler builds it
// directly from the inbound *http.Request.
type InvokeRequest struct {
	Method  string
	Path    string
	Query   string // raw query string, without the leading "?"
	Headers map[string][]string
	Body    []byte
}

// InvokeResponse is the HTTP response a Cloud Run service invocation returns.
// A zero StatusCode is treated as 200 by the wire handler.
type InvokeResponse struct {
	StatusCode int
	Headers    map[string][]string
	Body       []byte
}

// JobConfig is the input to CreateJob / UpdateJob: the subset of the Cloud Run
// Job template CloudEmu models.
type JobConfig struct {
	Name                 string
	Containers           []Container
	TaskCount            int // tasks per execution; defaults to 1 when non-positive
	Parallelism          int
	MaxRetries           int    // 0 with MaxRetriesSet=false means the default of 3
	MaxRetriesSet        bool   // the caller sent maxRetries explicitly
	Location             string // region from the request path
	Project              string // project from the request path
	Etag                 string // update precondition; "" skips the check
	Timeout              string // task timeout as a duration string, e.g. "600s"
	ServiceAccount       string
	ExecutionEnvironment string // EXECUTION_ENVIRONMENT_GEN1 / _GEN2
	VPCAccess            *VpcAccess
	Labels               map[string]string
	Annotations          map[string]string
	// ValidateOnly validates the request and returns the defaulted job
	// without persisting anything.
	ValidateOnly bool
}

// RunOptions carries the jobs:run request body: overrides for this execution
// only, plus validateOnly.
type RunOptions struct {
	TaskCount          int    // 0 keeps the job's task count
	Timeout            string // "" keeps the job's task timeout
	ContainerOverrides []ContainerOverride
	ValidateOnly       bool
	Etag               string // job etag precondition
}

// ContainerOverride overrides one container of the job for a single run. Args
// replace the existing args (ClearArgs empties them); Env is merged by name.
type ContainerOverride struct {
	Name      string
	Args      []string
	ClearArgs bool
	Env       []EnvVar
}

// Container is one container in a job or service task template.
type Container struct {
	Name      string
	Image     string
	Command   []string              // entrypoint override
	Args      []string              // arguments to the entrypoint
	Env       []EnvVar              // environment variables, in declaration order
	Ports     []ContainerPort       // container ports (services)
	Resources *ResourceRequirements // cpu/memory limits and CPU behavior
}

// EnvVar is one container environment variable. Cloud Run env is an ordered
// list (not a map), so it round-trips in declaration order across GETs.
type EnvVar struct {
	Name  string
	Value string
	// Secret and SecretVersion are set for a variable sourced from Secret
	// Manager (valueSource.secretKeyRef) instead of a literal Value.
	Secret        string
	SecretVersion string
}

// ContainerPort is one exposed container port. Name is optional and selects the
// application protocol (e.g. "h2c" for HTTP/2 cleartext); ContainerPort is the
// port the container listens on.
type ContainerPort struct {
	Name          string
	ContainerPort int
}

// ResourceRequirements is a container's compute allocation: the limits map
// (e.g. {"cpu":"1000m","memory":"512Mi"}) plus CPU behavior toggles. Every
// Terraform/gcloud deploy sends and reads these back, so they must round-trip.
type ResourceRequirements struct {
	Limits          map[string]string
	CPUIdle         *bool
	StartupCPUBoost *bool
}

// VpcAccess is the VPC connectivity configuration of a job or service template.
type VpcAccess struct {
	Connector         string
	Egress            string // ALL_TRAFFIC / PRIVATE_RANGES_ONLY
	NetworkInterfaces []VpcNetworkInterface
}

// VpcNetworkInterface is one direct-VPC network interface.
type VpcNetworkInterface struct {
	Network    string
	Subnetwork string
	Tags       []string
}

// Job is a stored Cloud Run job. Name is the bare job id; the wire handler
// composes the fully qualified resource name from the request path.
type Job struct {
	Name     string
	Location string
	// LocationDefaulted marks a Location the create request did not name.
	LocationDefaulted      bool
	Project                string
	UID                    string
	Generation             int64
	ObservedGeneration     int64
	CreateTime             time.Time
	UpdateTime             time.Time
	LaunchStage            string
	ExecutionCount         int
	TaskCount              int
	Parallelism            int
	MaxRetries             int
	Timeout                string
	ServiceAccount         string
	ExecutionEnvironment   string
	VPCAccess              *VpcAccess
	Containers             []Container
	Labels                 map[string]string
	Annotations            map[string]string
	Conditions             []Condition
	TerminalCondition      *Condition
	LatestCreatedExecution *ExecutionReference
	Etag                   string
	Reconciling            bool
}

// ExecutionReference is the LatestCreatedExecution summary carried on a Job.
type ExecutionReference struct {
	Name           string
	CreateTime     time.Time
	CompletionTime time.Time
}

// Execution is one run-to-completion run of a job. Its counts reflect the
// observed outcome of its tasks: a task whose containers all exit 0 succeeds,
// otherwise it fails.
type Execution struct {
	Name           string
	JobName        string
	UID            string
	Generation     int64
	CreateTime     time.Time
	StartTime      time.Time
	CompletionTime time.Time
	TaskCount      int
	Timeout        string // task timeout in effect for this run ("" = the job's)
	SucceededCount int
	FailedCount    int
	RunningCount   int
	CancelledCount int
	Tasks          []Task
	Containers     []Container
	Conditions     []Condition
	LogURI         string
}

// Task is a single task instance within an execution. Cloud Run runs TaskCount
// tasks; each runs the execution's containers to completion.
type Task struct {
	Name       string // {execution}-{index}
	Execution  string // parent execution id
	Job        string // parent job id
	Index      int
	Retried    int
	State      string // "Succeeded", "Failed" or "Canceled"
	ExitCode   int    // the highest container exit code observed for the task
	Containers []ContainerStatus
}

// ContainerStatus is the observed outcome of one container in a task.
type ContainerStatus struct {
	Name     string
	State    string // "exited", "running", …
	ExitCode int
}

// Condition is a Cloud Run status condition (a subset of the real shape).
type Condition struct {
	Type    string // e.g. "Completed", "Ready"
	State   string // "CONDITION_SUCCEEDED", "CONDITION_FAILED", "CONDITION_PENDING"
	Message string
	Reason  string
}

// ServiceConfig is the input to CreateService / UpdateService: the subset of
// the Cloud Run Service the emulator models.
type ServiceConfig struct {
	Name                 string
	Location             string // GCP region from the request path, used for the *.run.app URL
	Project              string // project from the request path
	Description          string
	Ingress              string // INGRESS_TRAFFIC_ALL / _INTERNAL_ONLY / _INTERNAL_LOAD_BALANCER
	LaunchStage          string
	Containers           []Container
	ServiceAccount       string
	Timeout              string
	ExecutionEnvironment string
	// MaxInstanceRequestConcurrency is template.maxInstanceRequestConcurrency;
	// 0 means unset (the mock then fills in GCP's default).
	MaxInstanceRequestConcurrency int
	SessionAffinity               bool
	VPCAccess                     *VpcAccess
	Scaling                       *ServiceScaling
	Traffic                       []TrafficTarget
	Labels                        map[string]string
	Annotations                   map[string]string
	TemplateLabels                map[string]string // revisionTemplate.labels
	TemplateAnnotations           map[string]string // revisionTemplate.annotations (autoscaling.knative.dev/*)
	// UpdateMask names the top-level (or dotted template.*) field paths a PATCH
	// touches. Empty means full replace (a maskless PUT, as Terraform sends);
	// non-empty means merge only the named paths onto the existing service.
	UpdateMask []string
	// Revision is template.revision: an explicit name for the next revision.
	Revision string
	// Etag is the update precondition; "" skips the check.
	Etag string
	// AllowMissing turns an update of a missing service into a create.
	AllowMissing       bool
	InvokerIAMDisabled bool
	CustomAudiences    []string
	Client             string
	ClientVersion      string
	// MinInstances is the service-level scaling.minInstanceCount.
	MinInstances int
	// ValidateOnly validates the request and returns the defaulted service
	// without persisting anything (create/patch validateOnly=true).
	ValidateOnly bool
	// FunctionDeploy marks a deploy by Cloud Functions, whose own operation
	// covers it: the call leaves no Cloud Run operation.
	FunctionDeploy bool
}

// ServiceScaling is a service's revision-template scaling bounds.
type ServiceScaling struct {
	MinInstanceCount int
	MaxInstanceCount int
}

// TrafficTarget assigns a percentage (or a latest pointer) of ingress traffic
// to a revision, optionally under a named tag.
type TrafficTarget struct {
	Type     string // TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST / _REVISION
	Revision string
	Percent  int
	Tag      string
	URI      string // populated on the observed traffic status
}

// Service is a stored Cloud Run service serving HTTP ingress. Name is the bare
// service id; the wire handler composes the fully qualified resource name.
type Service struct {
	Name     string
	Location string
	// LocationDefaulted marks a Location the create request did not name.
	LocationDefaulted             bool
	Project                       string
	Revision                      string // template.revision, when the caller named it
	InvokerIAMDisabled            bool
	CustomAudiences               []string
	Client                        string
	ClientVersion                 string
	MinInstances                  int
	UID                           string
	Generation                    int64
	ObservedGeneration            int64
	CreateTime                    time.Time
	UpdateTime                    time.Time
	LaunchStage                   string
	Description                   string
	Ingress                       string
	Containers                    []Container
	ServiceAccount                string
	Timeout                       string
	ExecutionEnvironment          string
	MaxInstanceRequestConcurrency int
	SessionAffinity               bool
	VPCAccess                     *VpcAccess
	Scaling                       *ServiceScaling
	Traffic                       []TrafficTarget
	TrafficStatuses               []TrafficTarget
	URI                           string
	LatestReadyRevision           string
	LatestCreatedRevision         string
	Labels                        map[string]string
	Annotations                   map[string]string
	TemplateLabels                map[string]string // revisionTemplate.labels
	TemplateAnnotations           map[string]string // revisionTemplate.annotations
	Conditions                    []Condition
	TerminalCondition             *Condition
	Etag                          string
	Reconciling                   bool
}

// Revision is one immutable revision materialized from a service's template.
type Revision struct {
	Name                          string
	Labels                        map[string]string
	Annotations                   map[string]string
	UID                           string
	Generation                    int64
	Service                       string
	CreateTime                    time.Time
	UpdateTime                    time.Time
	LaunchStage                   string
	Containers                    []Container
	ServiceAccount                string
	Timeout                       string
	ExecutionEnvironment          string
	MaxInstanceRequestConcurrency int
	SessionAffinity               bool
	VPCAccess                     *VpcAccess
	Scaling                       *ServiceScaling
	Conditions                    []Condition
	Etag                          string
}
