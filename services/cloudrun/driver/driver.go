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

// CancelOptions carries the cancel request's concurrency and dry-run controls.
type CancelOptions struct {
	Etag         string // when set it must match the stored etag
	ValidateOnly bool
}

// CloudRun is the control-plane surface for Cloud Run Jobs and Services.
//
// Every resource belongs to one project and location, so the same id may exist
// in several. A fully qualified projects/{p}/locations/{l}/... name addresses
// exactly one resource. A bare id is for callers with a single scope: on create
// it lands in the project and location of the config (by default the
// configured project and us-central1), and on lookup it matches in any scope,
// preferring that default one.
//
//cloudemu:primary
type CloudRun interface {
	// CreateJob stores a job spec. It does not run anything; RunJob does.
	// A config without a name gets a generated one.
	CreateJob(ctx context.Context, cfg JobConfig) (*Job, error)

	// GetJob returns a job by name. name may be the bare job id or a fully
	// qualified projects/…/jobs/{id} resource name.
	GetJob(ctx context.Context, name string) (*Job, error)

	// ListJobs returns every stored job, across projects and locations.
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

	// CancelExecutionWithOptions is CancelExecution with an etag precondition
	// and validateOnly.
	CancelExecutionWithOptions(ctx context.Context, name string, opts CancelOptions) (*Execution, error)

	// DeleteExecution removes an execution and returns the removed value.
	DeleteExecution(ctx context.Context, name string) (*Execution, error)

	// DeleteExecutionWithOptions is DeleteExecution with an etag precondition
	// and validateOnly.
	DeleteExecutionWithOptions(ctx context.Context, name string, opts DeleteOptions) (*Execution, error)

	// ListTasks returns the tasks of the named execution.
	ListTasks(ctx context.Context, executionName string) ([]Task, error)
	// ListTaskExecutions returns the executions a "-" wildcard name matches, each
	// with its tasks.
	ListTaskExecutions(ctx context.Context, executionName string) ([]Execution, error)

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

	// ListPageSize returns how many items a list call that asks for requested
	// items per page answers with: 0 means the default.
	ListPageSize(requested int) (int, error)

	// OperationFilter reads the filter of an operations list call.
	// It returns the done state the listed operations must have, nil for any.
	OperationFilter(filter string) (done *bool, err error)

	// CreateService stores a service spec and materializes its first Revision,
	// returning the reconciled service serving traffic at a stable URL. A config
	// without a name gets a generated one.
	CreateService(ctx context.Context, cfg ServiceConfig) (*Service, error)

	// GetService returns a service by name (bare service id or a fully
	// qualified projects/…/services/{id} resource name).
	GetService(ctx context.Context, name string) (*Service, error)

	// ListServices returns every stored service, across projects and locations.
	ListServices(ctx context.Context) ([]Service, error)

	// ListServicesIn returns the services of one project and location, as the v2
	// services.list does. The location cannot be the "-" wildcard.
	ListServicesIn(ctx context.Context, project, location string) ([]Service, error)

	// UpdateService applies an in-place update, materializing a new Revision
	// when the template changed or ForceNewRevision is set and bumping the
	// service generation, and returns the reconciled service.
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

	// RegisterHandler plugs a Go handler in for the named service, standing in for its container image so Invoke actually runs code instead
	// of returning the echo stub. A bare id covers the service in every project
	// and location, a fully qualified name only that one. Registering nil clears a previously
	// registered handler.
	RegisterHandler(name string, handler HandlerFunc)

	// OwnsJob and OwnsService report whether the project and location hold the
	// named job or service. The server routes the v1 jobs and services paths,
	// shared with Cloud Scheduler and Dataproc Metastore, by them.
	OwnsJob(project, location, id string) bool
	OwnsService(project, location, id string) bool
	// ServiceNameInScope and JobNameInScope are the full names of the service
	// and job those report.
	ServiceNameInScope(project, location, id string) (string, bool)
	JobNameInScope(project, location, id string) (string, bool)
	// GetTriggerService returns the service an Eventarc destination of project
	// names, by id and region or by full name.
	GetTriggerService(ctx context.Context, project, region, service string) (*Service, error)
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
	LaunchStage          string // "" means GA
	VPCAccess            *VpcAccess
	Labels               map[string]string
	Annotations          map[string]string
	Settings             JobSettings
	ExecutionTemplate    ExecutionSettings // of the template
	Task                 TaskSettings      // of the task template
	// AllowMissing turns an update of a missing job into a create.
	AllowMissing bool
	// KnativeAPI marks a v1 (Knative) request, whose labels and annotations may
	// use the system namespaces the v2 API rejects.
	KnativeAPI bool
	// Unreadable lists the v1 annotations whose value could not be read into
	// its field. A write that has any is refused.
	Unreadable []UnreadableValue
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

	WorkingDir      string
	VolumeMounts    []VolumeMount
	StartupProbe    *Probe
	LivenessProbe   *Probe
	ReadinessProbe  *Probe
	DependsOn       []string // names of the containers that must start before this one
	BaseImageURI    string
	SandboxLauncher *bool
	SourceCode      *SourceCode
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
	// Unset marks a port the caller gave no number, as opposed to an explicit 0.
	// The provider fills in the default and clears it, so a stored port never has it.
	Unset bool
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
	Settings               JobSettings
	ExecutionTemplate      ExecutionSettings
	Task                   TaskSettings
	Conditions             []Condition
	TerminalCondition      *Condition
	LatestCreatedExecution *ExecutionReference
	Etag                   string
	Reconciling            bool
	// DeleteTime and ExpireTime are set only on the value a delete returns.
	DeleteTime time.Time
	ExpireTime time.Time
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
	Name               string
	JobName            string
	Project            string
	Location           string
	UID                string
	Generation         int64
	ObservedGeneration int64
	CreateTime         time.Time
	StartTime          time.Time
	CompletionTime     time.Time
	UpdateTime         time.Time
	LaunchStage        string
	TaskCount          int
	Parallelism        int    // tasks that may run at once, at most TaskCount
	Timeout            string // task timeout in effect for this run ("" = the job's)
	// What the run took from the job's template.
	MaxRetries           int
	ServiceAccount       string
	ExecutionEnvironment string
	VPCAccess            *VpcAccess
	Settings             ExecutionSettings
	Task                 TaskSettings
	SucceededCount       int
	FailedCount          int
	RunningCount         int
	CancelledCount       int
	Tasks                []Task
	Containers           []Container
	Conditions           []Condition
	LogURI               string
	Etag                 string
	// DeleteTime and ExpireTime are set only on the value a delete returns.
	DeleteTime time.Time
	ExpireTime time.Time
}

// Task is a single task instance within an execution. Cloud Run runs TaskCount
// tasks; each runs the execution's containers to completion.
type Task struct {
	Name       string // {execution}-{index}
	UID        string
	Execution  string // parent execution id
	Job        string // parent job id
	Location   string // region of the execution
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
	// UpdateMask names the Service field paths a PATCH touches, nested ones
	// dotted (template.scaling.maxInstanceCount). A path that is no field of
	// Service is an InvalidArgument error. Empty means full replace (a maskless PUT, as Terraform sends);
	// non-empty means merge only the named paths onto the existing service.
	UpdateMask []string
	// Revision is template.revision: an explicit name for the next revision.
	Revision string
	// Etag is the update precondition; "" skips the check.
	Etag string
	// AllowMissing turns an update of a missing service into a create.
	AllowMissing bool
	// ForceNewRevision makes an update cut a revision even when the template is
	// unchanged.
	ForceNewRevision   bool
	InvokerIAMDisabled bool
	CustomAudiences    []string
	Client             string
	ClientVersion      string
	// The service-level scaling: minInstanceCount, maxInstanceCount, scalingMode
	// (AUTOMATIC / MANUAL) and manualInstanceCount.
	MinInstances    int
	MaxInstances    int
	ScalingMode     string
	ManualInstances *int
	Settings        ServiceSettings
	Template        RevisionSettings
	// KnativeAPI marks a v1 (Knative) request, whose labels and annotations may
	// use the system namespaces the v2 API rejects.
	KnativeAPI bool
	// Unreadable lists the v1 annotations whose value could not be read into
	// its field. A write that has any is refused.
	Unreadable []UnreadableValue
	// Manifest is what a v1 (Knative) manifest says about itself; nil for a v2
	// request.
	Manifest *ServiceManifest
	// ValidateOnly validates the request and returns the defaulted service
	// without persisting anything (create/patch validateOnly=true).
	ValidateOnly bool
	// FunctionDeploy marks a deploy by Cloud Functions, whose own operation
	// covers it: the call leaves no Cloud Run operation.
	FunctionDeploy bool
}

// UnreadableValue is a value of a request that does not have the form its field
// takes: Field holds Value, where Want names the form.
type UnreadableValue struct {
	Field string
	Value string
	Want  string
}

// ServiceManifest holds the fields of a v1 service manifest that must agree with
// the request it is sent in. An empty Name or Namespace agrees with any.
type ServiceManifest struct {
	APIVersion string
	Kind       string
	Name       string
	Namespace  string // project ID or number
}

// ServiceScaling is a service's revision-template scaling bounds.
type ServiceScaling struct {
	MinInstanceCount int
	MaxInstanceCount int
	// The load targets that start new instances; nil means unset, 0 disables one.
	CPUUtilization         *float64
	ConcurrencyUtilization *float64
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
	MaxInstances                  int
	ScalingMode                   string
	ManualInstances               *int
	Settings                      ServiceSettings
	Template                      RevisionSettings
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
	// DeleteTime and ExpireTime are set only on the value a delete returns.
	DeleteTime time.Time
	ExpireTime time.Time
}

// Revision is one immutable revision materialized from a service's template.
type Revision struct {
	Name                          string
	Labels                        map[string]string
	Annotations                   map[string]string
	UID                           string
	Generation                    int64
	ObservedGeneration            int64
	Service                       string
	Project                       string
	Location                      string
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
	Template                      RevisionSettings
	Conditions                    []Condition
	LogURI                        string
	Etag                          string
	// DeleteTime and ExpireTime are set only on the value a delete returns.
	DeleteTime time.Time
	ExpireTime time.Time
}
