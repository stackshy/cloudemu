package driver

import (
	"encoding/json"
	"time"
)

// TypeJobs is the ARM resource-type segment of a job.
const TypeJobs = "jobs"

// JobReplicas is the replica setting every trigger type shares.
type JobReplicas struct {
	ReplicaCompletionCount *int32 `json:"replicaCompletionCount,omitempty"`
	Parallelism            *int32 `json:"parallelism,omitempty"`
}

// JobSchedule is configuration.scheduleTriggerConfig. The cron expression is
// evaluated in UTC.
type JobSchedule struct {
	JobReplicas
	CronExpression string `json:"cronExpression"`
}

// JobEvent is configuration.eventTriggerConfig.
type JobEvent struct {
	JobReplicas
	Scale *JobScale `json:"scale,omitempty"`
}

// JobScale is the scaling setting of an event-driven job.
type JobScale struct {
	PollingInterval *int32         `json:"pollingInterval,omitempty"`
	MinExecutions   *int32         `json:"minExecutions,omitempty"`
	MaxExecutions   *int32         `json:"maxExecutions,omitempty"`
	Rules           []JobScaleRule `json:"rules,omitempty"`
}

// JobScaleRule is one scaler of an event-driven job.
type JobScaleRule struct {
	Name     string          `json:"name,omitempty"`
	Type     string          `json:"type,omitempty"`
	Metadata map[string]any  `json:"metadata,omitempty"`
	Auth     []ScaleRuleAuth `json:"auth,omitempty"`
	Identity string          `json:"identity,omitempty"`
}

// ScaleRuleAuth passes a job secret to a scaler parameter.
type ScaleRuleAuth struct {
	SecretRef        string `json:"secretRef,omitempty"`
	TriggerParameter string `json:"triggerParameter,omitempty"`
}

// RegistryCredentials is one private registry a job pulls from.
// PasswordSecretRef names a secret, it is not the password.
type RegistryCredentials struct {
	Server            string `json:"server,omitempty"`
	Username          string `json:"username,omitempty"`
	PasswordSecretRef string `json:"passwordSecretRef,omitempty"`
	Identity          string `json:"identity,omitempty"`
}

// IdentitySetting says in which phase a managed identity is available.
type IdentitySetting struct {
	Identity  string `json:"identity"`
	Lifecycle string `json:"lifecycle,omitempty"`
}

// JobConfiguration is properties.configuration of a job. The JSON names are the
// ARM names.
type JobConfiguration struct {
	TriggerType           string                `json:"triggerType,omitempty"`
	ReplicaTimeout        int32                 `json:"replicaTimeout,omitempty"`
	ReplicaRetryLimit     *int32                `json:"replicaRetryLimit,omitempty"`
	ManualTriggerConfig   *JobReplicas          `json:"manualTriggerConfig,omitempty"`
	ScheduleTriggerConfig *JobSchedule          `json:"scheduleTriggerConfig,omitempty"`
	EventTriggerConfig    *JobEvent             `json:"eventTriggerConfig,omitempty"`
	Registries            []RegistryCredentials `json:"registries,omitempty"`
	Secrets               []AppSecret           `json:"secrets,omitempty"`
	IdentitySettings      []IdentitySetting     `json:"identitySettings,omitempty"`
}

// VolumeMount mounts one of the template's volumes into a container.
type VolumeMount struct {
	VolumeName string `json:"volumeName,omitempty"`
	MountPath  string `json:"mountPath,omitempty"`
	SubPath    string `json:"subPath,omitempty"`
}

// JobContainer is one container or init container of a job. Probes are kept as
// sent.
type JobContainer struct {
	Container
	Command      []string        `json:"command,omitempty"`
	Args         []string        `json:"args,omitempty"`
	VolumeMounts []VolumeMount   `json:"volumeMounts,omitempty"`
	Probes       json.RawMessage `json:"probes,omitempty"`
}

// SecretVolumeItem maps a secret to a file in a secret volume.
type SecretVolumeItem struct {
	SecretRef string `json:"secretRef,omitempty"`
	Path      string `json:"path,omitempty"`
}

// Volume is one volume of a job template.
type Volume struct {
	Name         string             `json:"name,omitempty"`
	StorageType  string             `json:"storageType,omitempty"`
	StorageName  string             `json:"storageName,omitempty"`
	MountOptions string             `json:"mountOptions,omitempty"`
	Secrets      []SecretVolumeItem `json:"secrets,omitempty"`
}

// JobTemplate is properties.template of a job.
type JobTemplate struct {
	Containers     []JobContainer `json:"containers,omitempty"`
	InitContainers []JobContainer `json:"initContainers,omitempty"`
	Volumes        []Volume       `json:"volumes,omitempty"`
}

// Job is a stored Container Apps job.
type Job struct {
	ManagedIdentity
	Subscription        string            `json:"subscription"`
	ResourceGroup       string            `json:"resourceGroup"`
	Name                string            `json:"name"`
	Location            string            `json:"location"`
	Tags                map[string]string `json:"tags,omitempty"`
	EnvironmentID       string            `json:"environmentId,omitempty"`
	WorkloadProfileName string            `json:"workloadProfileName,omitempty"`
	Configuration       JobConfiguration  `json:"configuration"`
	Template            JobTemplate       `json:"template"`
	// ScheduledThrough is the time up to which scheduled runs are recorded.
	ScheduledThrough time.Time `json:"scheduledThrough"`
}

// ARMID returns the fully-qualified ARM id for the job.
func (j *Job) ARMID() string {
	return ARMID(j.Subscription, j.ResourceGroup, TypeJobs, j.Name)
}

// JobInput carries the mutable fields of a job create or update.
type JobInput struct {
	Location            string
	Tags                map[string]string
	EnvironmentID       string
	WorkloadProfileName string
	Configuration       JobConfiguration
	Template            JobTemplate
	IdentityType        string
	UserAssignedIDs     []string
}
