package cloudrun

import (
	"bytes"
	"encoding/json"
	"strconv"

	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

// flexInt is an int64 that v1 writes as a number or, for job fields, a string.
type flexInt int64

// UnmarshalJSON accepts both 600 and "600".
func (f *flexInt) UnmarshalJSON(b []byte) error {
	b = bytes.Trim(b, `"`)
	if len(b) == 0 || string(b) == "null" {
		return nil
	}

	n, err := strconv.ParseInt(string(b), 10, 64)
	if err != nil {
		return &json.UnmarshalTypeError{Value: "string " + string(b), Field: "timeoutSeconds"}
	}

	*f = flexInt(n)

	return nil
}

type knMeta struct {
	Name              string            `json:"name,omitempty"`
	Namespace         string            `json:"namespace,omitempty"`
	SelfLink          string            `json:"selfLink,omitempty"`
	UID               string            `json:"uid,omitempty"`
	ResourceVersion   string            `json:"resourceVersion,omitempty"`
	Generation        int64             `json:"generation,omitempty"`
	CreationTimestamp string            `json:"creationTimestamp,omitempty"`
	Labels            map[string]string `json:"labels,omitempty"`
	Annotations       map[string]string `json:"annotations,omitempty"`
}

type knCondition struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	Reason             string `json:"reason,omitempty"`
	Message            string `json:"message,omitempty"`
	LastTransitionTime string `json:"lastTransitionTime,omitempty"`
}

type knEnv struct {
	Name      string     `json:"name"`
	Value     string     `json:"value,omitempty"`
	ValueFrom *knEnvFrom `json:"valueFrom,omitempty"`
}

type knEnvFrom struct {
	SecretKeyRef *knSecretKey `json:"secretKeyRef,omitempty"`
}

type knSecretKey struct {
	Name string `json:"name,omitempty"`
	Key  string `json:"key,omitempty"`
}

type knContainer struct {
	Name      string          `json:"name,omitempty"`
	Image     string          `json:"image"`
	Command   []string        `json:"command,omitempty"`
	Args      []string        `json:"args,omitempty"`
	Env       []knEnv         `json:"env,omitempty"`
	Ports     []containerPort `json:"ports,omitempty"`
	Resources *knResources    `json:"resources,omitempty"`

	WorkingDir      string               `json:"workingDir,omitempty"`
	VolumeMounts    []driver.VolumeMount `json:"volumeMounts,omitempty"`
	StartupProbe    *driver.Probe        `json:"startupProbe,omitempty"`
	LivenessProbe   *driver.Probe        `json:"livenessProbe,omitempty"`
	ReadinessProbe  *driver.Probe        `json:"readinessProbe,omitempty"`
	SandboxLauncher *bool                `json:"sandboxLauncher,omitempty"`
}

type knResources struct {
	Limits map[string]string `json:"limits,omitempty"`
}

type knPodSpec struct {
	ContainerConcurrency int           `json:"containerConcurrency,omitempty"`
	TimeoutSeconds       flexInt       `json:"timeoutSeconds,omitempty"`
	ServiceAccountName   string        `json:"serviceAccountName,omitempty"`
	Containers           []knContainer `json:"containers"`

	Volumes      []knVolume        `json:"volumes,omitempty"`
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
}

type knRevisionTemplate struct {
	Metadata knMeta    `json:"metadata"`
	Spec     knPodSpec `json:"spec"`
}

type knTraffic struct {
	RevisionName   string `json:"revisionName,omitempty"`
	LatestRevision bool   `json:"latestRevision,omitempty"`
	Percent        int    `json:"percent,omitempty"`
	Tag            string `json:"tag,omitempty"`
	URL            string `json:"url,omitempty"`
}

type knAddress struct {
	URL string `json:"url,omitempty"`
}

type knServiceSpec struct {
	Template knRevisionTemplate `json:"template"`
	Traffic  []knTraffic        `json:"traffic,omitempty"`
}

type knServiceStatus struct {
	ObservedGeneration        int64         `json:"observedGeneration,omitempty"`
	Conditions                []knCondition `json:"conditions,omitempty"`
	LatestReadyRevisionName   string        `json:"latestReadyRevisionName,omitempty"`
	LatestCreatedRevisionName string        `json:"latestCreatedRevisionName,omitempty"`
	Traffic                   []knTraffic   `json:"traffic,omitempty"`
	URL                       string        `json:"url,omitempty"`
	Address                   *knAddress    `json:"address,omitempty"`
}

type knService struct {
	APIVersion string          `json:"apiVersion"`
	Kind       string          `json:"kind"`
	Metadata   knMeta          `json:"metadata"`
	Spec       knServiceSpec   `json:"spec"`
	Status     knServiceStatus `json:"status"`
}

type knRevisionStatus struct {
	ObservedGeneration int64         `json:"observedGeneration,omitempty"`
	Conditions         []knCondition `json:"conditions,omitempty"`
	ImageDigest        string        `json:"imageDigest,omitempty"`
	LogURL             string        `json:"logUrl,omitempty"`
}

type knRevision struct {
	APIVersion string           `json:"apiVersion"`
	Kind       string           `json:"kind"`
	Metadata   knMeta           `json:"metadata"`
	Spec       knPodSpec        `json:"spec"`
	Status     knRevisionStatus `json:"status"`
}

type knRouteSpec struct {
	Traffic []knTraffic `json:"traffic,omitempty"`
}

type knRoute struct {
	APIVersion string          `json:"apiVersion"`
	Kind       string          `json:"kind"`
	Metadata   knMeta          `json:"metadata"`
	Spec       knRouteSpec     `json:"spec"`
	Status     knServiceStatus `json:"status"`
}

// knExecutionSpec is the ExecutionSpec shared by jobs and executions.
type knExecutionSpec struct {
	Parallelism int            `json:"parallelism,omitempty"`
	TaskCount   int            `json:"taskCount,omitempty"`
	Template    knTaskTemplate `json:"template"`
}

type knTaskTemplate struct {
	Spec knTaskSpec `json:"spec"`
}

// knTaskSpec is the job task spec; unlike a revision spec, v1 carries its
// timeoutSeconds as a string.
type knTaskSpec struct {
	Containers         []knContainer `json:"containers"`
	MaxRetries         *int          `json:"maxRetries,omitempty"`
	TimeoutSeconds     quotedInt     `json:"timeoutSeconds,omitempty"`
	ServiceAccountName string        `json:"serviceAccountName,omitempty"`

	Volumes      []knVolume        `json:"volumes,omitempty"`
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
}

// quotedInt is a flexInt that encodes as a JSON string.
type quotedInt int64

// UnmarshalJSON accepts both 600 and "600".
func (q *quotedInt) UnmarshalJSON(b []byte) error { return (*flexInt)(q).UnmarshalJSON(b) }

// MarshalJSON writes the string form.
func (q quotedInt) MarshalJSON() ([]byte, error) {
	return []byte(`"` + strconv.FormatInt(int64(q), 10) + `"`), nil
}

type knExecutionTemplate struct {
	Metadata knMeta          `json:"metadata"`
	Spec     knExecutionSpec `json:"spec"`
}

type knJobSpec struct {
	Template knExecutionTemplate `json:"template"`
}

type knExecutionRef struct {
	Name                string `json:"name,omitempty"`
	CreationTimestamp   string `json:"creationTimestamp,omitempty"`
	CompletionTimestamp string `json:"completionTimestamp,omitempty"`
}

type knJobStatus struct {
	ObservedGeneration     int64           `json:"observedGeneration,omitempty"`
	Conditions             []knCondition   `json:"conditions,omitempty"`
	ExecutionCount         int             `json:"executionCount,omitempty"`
	LatestCreatedExecution *knExecutionRef `json:"latestCreatedExecution,omitempty"`
}

type knJob struct {
	APIVersion string      `json:"apiVersion"`
	Kind       string      `json:"kind"`
	Metadata   knMeta      `json:"metadata"`
	Spec       knJobSpec   `json:"spec"`
	Status     knJobStatus `json:"status"`
}

type knExecutionStatus struct {
	ObservedGeneration int64         `json:"observedGeneration,omitempty"`
	Conditions         []knCondition `json:"conditions,omitempty"`
	StartTime          string        `json:"startTime,omitempty"`
	CompletionTime     string        `json:"completionTime,omitempty"`
	RunningCount       int           `json:"runningCount,omitempty"`
	SucceededCount     int           `json:"succeededCount,omitempty"`
	FailedCount        int           `json:"failedCount,omitempty"`
	CancelledCount     int           `json:"cancelledCount,omitempty"`
	LogURI             string        `json:"logUri,omitempty"`
}

type knExecution struct {
	APIVersion string            `json:"apiVersion"`
	Kind       string            `json:"kind"`
	Metadata   knMeta            `json:"metadata"`
	Spec       knExecutionSpec   `json:"spec"`
	Status     knExecutionStatus `json:"status"`
}

type knTaskStatus struct {
	Index             int                `json:"index"`
	Retried           int                `json:"retried,omitempty"`
	Conditions        []knCondition      `json:"conditions,omitempty"`
	StartTime         string             `json:"startTime,omitempty"`
	CompletionTime    string             `json:"completionTime,omitempty"`
	LastAttemptResult *taskAttemptResult `json:"lastAttemptResult,omitempty"`
}

type knTask struct {
	APIVersion string       `json:"apiVersion"`
	Kind       string       `json:"kind"`
	Metadata   knMeta       `json:"metadata"`
	Spec       knTaskSpec   `json:"spec"`
	Status     knTaskStatus `json:"status"`
}

type knRunRequest struct {
	Overrides *struct {
		ContainerOverrides []containerOverride `json:"containerOverrides,omitempty"`
		TaskCount          int                 `json:"taskCount,omitempty"`
		TimeoutSeconds     flexInt             `json:"timeoutSeconds,omitempty"`
	} `json:"overrides,omitempty"`
}
