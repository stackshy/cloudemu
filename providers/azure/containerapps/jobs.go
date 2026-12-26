package containerapps

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Trigger types of a job. Any job can also be started by hand.
const (
	TriggerManual   = "Manual"
	TriggerSchedule = "Schedule"
	TriggerEvent    = "Event"
)

const (
	typeJobs = "jobs"

	// Documented defaults of the trigger settings.
	defaultJobReplicas     = 1
	defaultPollingInterval = 30
	defaultMaxExecutions   = 100
)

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
	return armID(j.Subscription, j.ResourceGroup, typeJobs, j.Name)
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

// CreateOrUpdateJob creates or replaces a job. Its environment must exist. It
// returns the stored job and whether it is new.
//
//cloudemu:operation arm
func (m *Mock) CreateOrUpdateJob(_ context.Context, sub, rg, name string, in *JobInput) (Job, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.putJobLocked(sub, rg, name, in)
}

// UpdateJob changes an existing job. change gets the current job, secret values
// included, and returns the new input; it runs under the lock and must not call
// back into the mock.
func (m *Mock) UpdateJob(
	_ context.Context, sub, rg, name string, change func(Job) (*JobInput, error),
) (Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	job, ok := m.jobs.Get(key(sub, rg, typeJobs, name))
	if !ok {
		return Job{}, jobNotFound(name)
	}

	in, err := change(cloneJob(&job))
	if err != nil {
		return Job{}, err
	}

	dropOldTrigger(&in.Configuration, job.Configuration.TriggerType)

	job, _, err = m.putJobLocked(sub, rg, name, in)

	return job, err
}

func (m *Mock) putJobLocked(sub, rg, name string, in *JobInput) (Job, bool, error) {
	cfg := cloneJobConfiguration(&in.Configuration)
	if err := prepareJobConfiguration(&cfg); err != nil {
		return Job{}, false, err
	}

	k := key(sub, rg, typeJobs, name)

	job, existed := m.jobs.Get(k)

	location, err := keepLocation(rg, name, job.Location, in.Location)
	if err != nil {
		return Job{}, false, err
	}

	if err := m.checkEnvironmentLocked(in.EnvironmentID, location); err != nil {
		return Job{}, false, err
	}

	if existed {
		// Runs that were due under the old schedule still happened.
		m.recordDueRunsLocked(k, &job)
	} else {
		job = Job{Subscription: sub, ResourceGroup: rg, Name: name}
	}

	job.Location = location
	job.Tags = maps.Clone(in.Tags)
	job.EnvironmentID = in.EnvironmentID
	job.WorkloadProfileName = in.WorkloadProfileName
	job.Configuration = cfg
	job.Template = cloneJobTemplate(&in.Template)
	job.ManagedIdentity = newManagedIdentity("principal/job/"+job.ARMID(), in.IdentityType, in.UserAssignedIDs)
	job.ScheduledThrough = m.clock.Now().UTC()

	m.jobs.Set(k, job)

	return cloneJob(&job), !existed, nil
}

// GetJob returns the job or a NotFound error.
func (m *Mock) GetJob(_ context.Context, sub, rg, name string) (Job, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	job, ok := m.jobs.Get(key(sub, rg, typeJobs, name))
	if !ok {
		return Job{}, jobNotFound(name)
	}

	return cloneJob(&job), nil
}

// DeleteJob removes a job and its executions, reporting whether it existed.
func (m *Mock) DeleteJob(_ context.Context, sub, rg, name string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.deleteJobLocked(key(sub, rg, typeJobs, name)), nil
}

func (m *Mock) deleteJobLocked(k string) bool {
	for _, ek := range m.executionKeysLocked(k) {
		m.executions.Delete(ek)
	}

	return m.jobs.Delete(k)
}

// ListJobSecrets returns the job's secrets with their values.
func (m *Mock) ListJobSecrets(ctx context.Context, sub, rg, name string) ([]AppSecret, error) {
	job, err := m.GetJob(ctx, sub, rg, name)
	if err != nil {
		return nil, err
	}

	return job.Configuration.Secrets, nil
}

// ListJobsByResourceGroup returns every job in sub/rg by name.
func (m *Mock) ListJobsByResourceGroup(_ context.Context, sub, rg string) ([]Job, error) {
	return m.filterJobs(func(j *Job) bool {
		return strings.EqualFold(j.Subscription, sub) && strings.EqualFold(j.ResourceGroup, rg)
	}), nil
}

// ListJobsBySubscription returns every job in sub by name.
func (m *Mock) ListJobsBySubscription(_ context.Context, sub string) ([]Job, error) {
	return m.filterJobs(func(j *Job) bool { return strings.EqualFold(j.Subscription, sub) }), nil
}

// DiscoverJobs returns every stored job, for the inventory walk.
func (m *Mock) DiscoverJobs(_ context.Context) ([]Job, error) {
	return m.filterJobs(func(*Job) bool { return true }), nil
}

func (m *Mock) filterJobs(pred func(*Job) bool) []Job {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := filterSorted(m.jobs.SortedValues(), pred, func(j *Job) string { return j.Name })
	for i := range out {
		out[i] = cloneJob(&out[i])
	}

	return out
}

func jobNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "container apps job %q not found", name)
}

// dropOldTrigger removes the settings of the previous trigger type when an update
// changes the type.
func dropOldTrigger(cfg *JobConfiguration, oldType string) {
	if cmp.Or(cfg.TriggerType, TriggerManual) == oldType {
		return
	}

	switch oldType {
	case TriggerManual:
		cfg.ManualTriggerConfig = nil
	case TriggerSchedule:
		cfg.ScheduleTriggerConfig = nil
	case TriggerEvent:
		cfg.EventTriggerConfig = nil
	}
}

// prepareJobConfiguration checks the trigger settings and fills in the
// documented defaults.
func prepareJobConfiguration(cfg *JobConfiguration) error {
	if cfg.ReplicaTimeout < 1 {
		return cerrors.New(cerrors.InvalidArgument, "configuration.replicaTimeout is required and must be at least 1.")
	}

	switch cfg.TriggerType {
	case "", TriggerManual:
		cfg.TriggerType = TriggerManual

		if cfg.ManualTriggerConfig == nil {
			cfg.ManualTriggerConfig = &JobReplicas{}
		}

		defaultReplicas(cfg.ManualTriggerConfig)
	case TriggerSchedule:
		if cfg.ScheduleTriggerConfig == nil || cfg.ScheduleTriggerConfig.CronExpression == "" {
			return cerrors.New(cerrors.InvalidArgument,
				"configuration.scheduleTriggerConfig.cronExpression is required when triggerType is Schedule.")
		}

		if _, err := parseSchedule(cfg.ScheduleTriggerConfig.CronExpression); err != nil {
			return err
		}

		defaultReplicas(&cfg.ScheduleTriggerConfig.JobReplicas)
	case TriggerEvent:
		if cfg.EventTriggerConfig == nil {
			cfg.EventTriggerConfig = &JobEvent{}
		}

		defaultEvent(cfg.EventTriggerConfig)
	default:
		return cerrors.Newf(cerrors.InvalidArgument,
			"configuration.triggerType %q is not one of Manual, Schedule, Event.", cfg.TriggerType)
	}

	return nil
}

func defaultReplicas(r *JobReplicas) {
	setDefault(&r.ReplicaCompletionCount, defaultJobReplicas)
	setDefault(&r.Parallelism, defaultJobReplicas)
}

func defaultEvent(e *JobEvent) {
	defaultReplicas(&e.JobReplicas)

	if e.Scale == nil {
		e.Scale = &JobScale{}
	}

	setDefault(&e.Scale.PollingInterval, defaultPollingInterval)
	setDefault(&e.Scale.MinExecutions, 0)
	setDefault(&e.Scale.MaxExecutions, defaultMaxExecutions)
}

func setDefault(field **int32, v int32) {
	if *field == nil {
		*field = &v
	}
}

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}

	v := *p

	return &v
}

func cloneJob(j *Job) Job {
	out := *j
	out.Tags = maps.Clone(j.Tags)
	out.UserAssignedIdentities = maps.Clone(j.UserAssignedIdentities)
	out.Configuration = cloneJobConfiguration(&j.Configuration)
	out.Template = cloneJobTemplate(&j.Template)

	return out
}

func cloneReplicas(r *JobReplicas) JobReplicas {
	return JobReplicas{
		ReplicaCompletionCount: clonePtr(r.ReplicaCompletionCount), Parallelism: clonePtr(r.Parallelism),
	}
}

func cloneJobConfiguration(c *JobConfiguration) JobConfiguration {
	out := *c
	out.ReplicaRetryLimit = clonePtr(c.ReplicaRetryLimit)
	out.Registries = slices.Clone(c.Registries)
	out.Secrets = slices.Clone(c.Secrets)
	out.IdentitySettings = slices.Clone(c.IdentitySettings)

	if c.ManualTriggerConfig != nil {
		r := cloneReplicas(c.ManualTriggerConfig)
		out.ManualTriggerConfig = &r
	}

	if s := c.ScheduleTriggerConfig; s != nil {
		out.ScheduleTriggerConfig = &JobSchedule{JobReplicas: cloneReplicas(&s.JobReplicas), CronExpression: s.CronExpression}
	}

	if e := c.EventTriggerConfig; e != nil {
		out.EventTriggerConfig = &JobEvent{JobReplicas: cloneReplicas(&e.JobReplicas), Scale: cloneJobScale(e.Scale)}
	}

	return out
}

func cloneJobScale(s *JobScale) *JobScale {
	if s == nil {
		return nil
	}

	out := &JobScale{
		PollingInterval: clonePtr(s.PollingInterval),
		MinExecutions:   clonePtr(s.MinExecutions),
		MaxExecutions:   clonePtr(s.MaxExecutions),
		Rules:           slices.Clone(s.Rules),
	}

	for i := range out.Rules {
		out.Rules[i].Metadata = maps.Clone(s.Rules[i].Metadata)
		out.Rules[i].Auth = slices.Clone(s.Rules[i].Auth)
	}

	return out
}

func cloneJobTemplate(t *JobTemplate) JobTemplate {
	out := JobTemplate{
		Containers:     cloneJobContainers(t.Containers),
		InitContainers: cloneJobContainers(t.InitContainers),
		Volumes:        slices.Clone(t.Volumes),
	}

	for i := range out.Volumes {
		out.Volumes[i].Secrets = slices.Clone(t.Volumes[i].Secrets)
	}

	return out
}

func cloneJobContainers(in []JobContainer) []JobContainer {
	out := slices.Clone(in)

	for i := range out {
		out[i].Env = slices.Clone(in[i].Env)
		out[i].Resources = clonePtr(in[i].Resources)
		out[i].Command = slices.Clone(in[i].Command)
		out[i].Args = slices.Clone(in[i].Args)
		out[i].VolumeMounts = slices.Clone(in[i].VolumeMounts)
		out[i].Probes = slices.Clone(in[i].Probes)
	}

	return out
}
