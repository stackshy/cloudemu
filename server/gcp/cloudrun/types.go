package cloudrun

import "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"

// jobResource is the google.cloud.run.v2.Job wire shape (the subset CloudEmu
// models) returned by Get and inlined in create's Operation response.
type jobResource struct {
	Name                   string              `json:"name"`
	UID                    string              `json:"uid,omitempty"`
	Generation             string              `json:"generation,omitempty"`
	CreateTime             string              `json:"createTime,omitempty"`
	UpdateTime             string              `json:"updateTime,omitempty"`
	DeleteTime             string              `json:"deleteTime,omitempty"`
	ExpireTime             string              `json:"expireTime,omitempty"`
	LaunchStage            string              `json:"launchStage,omitempty"`
	ExecutionCount         int                 `json:"executionCount,omitempty"`
	Labels                 map[string]string   `json:"labels,omitempty"`
	Annotations            map[string]string   `json:"annotations,omitempty"`
	Template               execTemplate        `json:"template"`
	ObservedGeneration     string              `json:"observedGeneration,omitempty"`
	TerminalCondition      *condition          `json:"terminalCondition,omitempty"`
	Conditions             []condition         `json:"conditions,omitempty"`
	LatestCreatedExecution *executionReference `json:"latestCreatedExecution,omitempty"`
	Reconciling            bool                `json:"reconciling,omitempty"`
	Etag                   string              `json:"etag,omitempty"`

	driver.JobSettings
}

// execTemplate is Job.template: an ExecutionTemplate wrapping a TaskTemplate.
type execTemplate struct {
	driver.ExecutionSettings

	Parallelism int          `json:"parallelism,omitempty"`
	TaskCount   int          `json:"taskCount,omitempty"`
	Template    taskTemplate `json:"template"`
}

// taskTemplate is the per-task container spec plus its execution settings.
type taskTemplate struct {
	Containers           []container `json:"containers,omitempty"`
	MaxRetries           *int        `json:"maxRetries,omitempty"`
	Timeout              string      `json:"timeout,omitempty"`
	ServiceAccount       string      `json:"serviceAccount,omitempty"`
	ExecutionEnvironment string      `json:"executionEnvironment,omitempty"`
	VPCAccess            *vpcAccess  `json:"vpcAccess,omitempty"`

	driver.TaskSettings
}

type container struct {
	Name      string                `json:"name,omitempty"`
	Image     string                `json:"image"`
	Command   []string              `json:"command,omitempty"`
	Args      []string              `json:"args,omitempty"`
	Env       []envVar              `json:"env,omitempty"`
	Ports     []containerPort       `json:"ports,omitempty"`
	Resources *resourceRequirements `json:"resources,omitempty"`

	WorkingDir      string               `json:"workingDir,omitempty"`
	VolumeMounts    []driver.VolumeMount `json:"volumeMounts,omitempty"`
	StartupProbe    *driver.Probe        `json:"startupProbe,omitempty"`
	LivenessProbe   *driver.Probe        `json:"livenessProbe,omitempty"`
	ReadinessProbe  *driver.Probe        `json:"readinessProbe,omitempty"`
	DependsOn       []string             `json:"dependsOn,omitempty"`
	BaseImageURI    string               `json:"baseImageUri,omitempty"`
	SandboxLauncher *bool                `json:"sandboxLauncher,omitempty"`
	SourceCode      *sourceCode          `json:"sourceCode,omitempty"`
}

// sourceCode is Container.sourceCode. Cloud Run uploads an inlinedSource and
// returns the object it made; there is no upload here, so only a source that is
// already in Cloud Storage is kept.
type sourceCode struct {
	CloudStorageSource *cloudStorageSource `json:"cloudStorageSource,omitempty"`
}

type cloudStorageSource struct {
	Bucket     string    `json:"bucket,omitempty"`
	Object     string    `json:"object,omitempty"`
	Generation quotedInt `json:"generation,omitempty"`
}

// resourceRequirements is Container.resources: cpu/memory limits and CPU
// behavior toggles that every Terraform/gcloud deploy sends and reads back.
type resourceRequirements struct {
	Limits          map[string]string `json:"limits,omitempty"`
	CPUIdle         *bool             `json:"cpuIdle,omitempty"`
	StartupCPUBoost *bool             `json:"startupCpuBoost,omitempty"`
}

type containerPort struct {
	Name          string `json:"name,omitempty"`
	ContainerPort *int   `json:"containerPort,omitempty"`
}

type envVar struct {
	Name        string          `json:"name"`
	Value       string          `json:"value,omitempty"`
	ValueSource *envValueSource `json:"valueSource,omitempty"`
}

type envValueSource struct {
	SecretKeyRef *secretKeySelector `json:"secretKeyRef,omitempty"`
}

type secretKeySelector struct {
	Secret  string `json:"secret,omitempty"`
	Version string `json:"version,omitempty"`
}

type vpcAccess struct {
	Connector         string             `json:"connector,omitempty"`
	Egress            string             `json:"egress,omitempty"`
	NetworkInterfaces []networkInterface `json:"networkInterfaces,omitempty"`
}

type networkInterface struct {
	Network    string   `json:"network,omitempty"`
	Subnetwork string   `json:"subnetwork,omitempty"`
	Tags       []string `json:"tags,omitempty"`
}

type condition struct {
	Type    string `json:"type,omitempty"`
	State   string `json:"state,omitempty"`
	Message string `json:"message,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// executionReference is Job.latestCreatedExecution.
type executionReference struct {
	Name           string `json:"name,omitempty"`
	CreateTime     string `json:"createTime,omitempty"`
	CompletionTime string `json:"completionTime,omitempty"`
}

// executionResource is the google.cloud.run.v2.Execution wire shape inlined in
// the :run Operation response and returned by executions.get.
type executionResource struct {
	Name               string       `json:"name"`
	UID                string       `json:"uid,omitempty"`
	Generation         string       `json:"generation,omitempty"`
	ObservedGeneration string       `json:"observedGeneration,omitempty"`
	Job                string       `json:"job,omitempty"`
	CreateTime         string       `json:"createTime,omitempty"`
	StartTime          string       `json:"startTime,omitempty"`
	CompletionTime     string       `json:"completionTime,omitempty"`
	UpdateTime         string       `json:"updateTime,omitempty"`
	DeleteTime         string       `json:"deleteTime,omitempty"`
	ExpireTime         string       `json:"expireTime,omitempty"`
	LaunchStage        string       `json:"launchStage,omitempty"`
	Parallelism        int          `json:"parallelism,omitempty"`
	TaskCount          int          `json:"taskCount,omitempty"`
	SucceededCount     int          `json:"succeededCount,omitempty"`
	FailedCount        int          `json:"failedCount,omitempty"`
	RunningCount       int          `json:"runningCount,omitempty"`
	CancelledCount     int          `json:"cancelledCount,omitempty"`
	LogURI             string       `json:"logUri,omitempty"`
	Template           taskTemplate `json:"template,omitempty"`
	Conditions         []condition  `json:"conditions,omitempty"`
	Etag               string       `json:"etag,omitempty"`

	driver.ExecutionSettings
}

// listJobsResponse is the {jobs: [...]} envelope from jobs.list.
type listJobsResponse struct {
	Jobs          []jobResource `json:"jobs"`
	NextPageToken string        `json:"nextPageToken,omitempty"`
}

// listExecutionsResponse is the {executions: [...]} envelope from
// jobs.executions.list.
type listExecutionsResponse struct {
	Executions    []executionResource `json:"executions"`
	NextPageToken string              `json:"nextPageToken,omitempty"`
}

// operation is the google.longrunning.Operation envelope every mutating
// endpoint returns. Real Cloud Run returns done=false and clients poll; the
// emulator completes synchronously and returns done=true with the result
// inlined in response.
type operation struct {
	Name     string         `json:"name"`
	Metadata map[string]any `json:"metadata,omitempty"`
	Done     bool           `json:"done"`
	Response map[string]any `json:"response,omitempty"`
	Error    *opError       `json:"error,omitempty"`
}

type opError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// runRequest is the jobs:run body.
type runRequest struct {
	ValidateOnly bool          `json:"validateOnly,omitempty"`
	Etag         string        `json:"etag,omitempty"`
	Overrides    *runOverrides `json:"overrides,omitempty"`
}

type runOverrides struct {
	ContainerOverrides []containerOverride `json:"containerOverrides,omitempty"`
	TaskCount          int                 `json:"taskCount,omitempty"`
	Timeout            string              `json:"timeout,omitempty"`
}

type containerOverride struct {
	Name      string   `json:"name,omitempty"`
	Args      []string `json:"args,omitempty"`
	Env       []envVar `json:"env,omitempty"`
	ClearArgs bool     `json:"clearArgs,omitempty"`
}

// taskResource is the google.cloud.run.v2.Task wire shape.
type taskResource struct {
	Name               string             `json:"name"`
	UID                string             `json:"uid,omitempty"`
	Generation         string             `json:"generation,omitempty"`
	CreateTime         string             `json:"createTime,omitempty"`
	ScheduledTime      string             `json:"scheduledTime,omitempty"`
	StartTime          string             `json:"startTime,omitempty"`
	CompletionTime     string             `json:"completionTime,omitempty"`
	UpdateTime         string             `json:"updateTime,omitempty"`
	Job                string             `json:"job,omitempty"`
	Execution          string             `json:"execution,omitempty"`
	Containers         []container        `json:"containers,omitempty"`
	MaxRetries         int                `json:"maxRetries,omitempty"`
	Timeout            string             `json:"timeout,omitempty"`
	ServiceAccount     string             `json:"serviceAccount,omitempty"`
	ExecutionEnv       string             `json:"executionEnvironment,omitempty"`
	VPCAccess          *vpcAccess         `json:"vpcAccess,omitempty"`
	Labels             map[string]string  `json:"labels,omitempty"`
	Annotations        map[string]string  `json:"annotations,omitempty"`
	Etag               string             `json:"etag,omitempty"`
	Conditions         []condition        `json:"conditions,omitempty"`
	ObservedGeneration string             `json:"observedGeneration,omitempty"`
	Index              int                `json:"index"`
	Retried            int                `json:"retried"`
	LastAttemptResult  *taskAttemptResult `json:"lastAttemptResult,omitempty"`
	LogURI             string             `json:"logUri,omitempty"`

	driver.TaskSettings
}

type taskAttemptResult struct {
	Status   *rpcStatus `json:"status,omitempty"`
	ExitCode int        `json:"exitCode"`
}

type rpcStatus struct {
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
}

type listTasksResponse struct {
	Tasks         []taskResource `json:"tasks"`
	NextPageToken string         `json:"nextPageToken,omitempty"`
}
