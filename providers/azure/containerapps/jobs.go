package containerapps

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/containerapps/driver"
)

// Trigger types of a job. Any job can also be started by hand.
const (
	TriggerManual   = "Manual"
	TriggerSchedule = "Schedule"
	TriggerEvent    = "Event"
)

const (
	// Documented defaults of the trigger settings.
	defaultJobReplicas     = 1
	defaultPollingInterval = 30
	defaultMaxExecutions   = 100
)

// CreateOrUpdateJob creates or replaces a job. Its environment must exist. It
// returns the stored job and whether it is new.
//
//cloudemu:operation arm
func (m *Mock) CreateOrUpdateJob(_ context.Context, sub, rg, name string, in *driver.JobInput) (driver.Job, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.putJobLocked(sub, rg, name, in)
}

// UpdateJob changes an existing job. change gets the current job, secret values
// included, and returns the new input; it runs under the lock and must not call
// back into the mock.
func (m *Mock) UpdateJob(
	_ context.Context, sub, rg, name string, change func(driver.Job) (*driver.JobInput, error),
) (driver.Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	job, ok := m.jobs.Get(key(sub, rg, driver.TypeJobs, name))
	if !ok {
		return driver.Job{}, jobNotFound(name)
	}

	in, err := change(cloneJob(&job))
	if err != nil {
		return driver.Job{}, err
	}

	dropOldTrigger(&in.Configuration, job.Configuration.TriggerType)

	job, _, err = m.putJobLocked(sub, rg, name, in)

	return job, err
}

func (m *Mock) putJobLocked(sub, rg, name string, in *driver.JobInput) (driver.Job, bool, error) {
	cfg := cloneJobConfiguration(&in.Configuration)
	if err := prepareJobConfiguration(&cfg); err != nil {
		return driver.Job{}, false, err
	}

	k := key(sub, rg, driver.TypeJobs, name)

	job, existed := m.jobs.Get(k)

	location, err := keepLocation(rg, name, job.Location, in.Location)
	if err != nil {
		return driver.Job{}, false, err
	}

	if err := m.checkEnvironmentLocked(in.EnvironmentID, location); err != nil {
		return driver.Job{}, false, err
	}

	if existed {
		// Runs that were due under the old schedule still happened.
		m.recordDueRunsLocked(k, &job)
	} else {
		job = driver.Job{Subscription: sub, ResourceGroup: rg, Name: name}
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
func (m *Mock) GetJob(_ context.Context, sub, rg, name string) (driver.Job, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	job, ok := m.jobs.Get(key(sub, rg, driver.TypeJobs, name))
	if !ok {
		return driver.Job{}, jobNotFound(name)
	}

	return cloneJob(&job), nil
}

// DeleteJob removes a job and its executions, reporting whether it existed.
func (m *Mock) DeleteJob(ctx context.Context, sub, rg, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.App/jobs", name)

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.deleteJobLocked(key(sub, rg, driver.TypeJobs, name)), nil
}

func (m *Mock) deleteJobLocked(k string) bool {
	for _, ek := range m.executionKeysLocked(k) {
		m.executions.Delete(ek)
	}

	return m.jobs.Delete(k)
}

// ListJobSecrets returns the job's secrets with their values.
func (m *Mock) ListJobSecrets(ctx context.Context, sub, rg, name string) ([]driver.AppSecret, error) {
	job, err := m.GetJob(ctx, sub, rg, name)
	if err != nil {
		return nil, err
	}

	return job.Configuration.Secrets, nil
}

// ListJobsByResourceGroup returns every job in sub/rg by name.
func (m *Mock) ListJobsByResourceGroup(_ context.Context, sub, rg string) ([]driver.Job, error) {
	return m.filterJobs(func(j *driver.Job) bool {
		return strings.EqualFold(j.Subscription, sub) && strings.EqualFold(j.ResourceGroup, rg)
	}), nil
}

// ListJobsBySubscription returns every job in sub by name.
func (m *Mock) ListJobsBySubscription(_ context.Context, sub string) ([]driver.Job, error) {
	return m.filterJobs(func(j *driver.Job) bool { return strings.EqualFold(j.Subscription, sub) }), nil
}

// DiscoverJobs returns every stored job, for the inventory walk.
func (m *Mock) DiscoverJobs(_ context.Context) ([]driver.Job, error) {
	return m.filterJobs(func(*driver.Job) bool { return true }), nil
}

func (m *Mock) filterJobs(pred func(*driver.Job) bool) []driver.Job {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := filterSorted(m.jobs.SortedValues(), pred, func(j *driver.Job) string { return j.Name })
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
func dropOldTrigger(cfg *driver.JobConfiguration, oldType string) {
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
func prepareJobConfiguration(cfg *driver.JobConfiguration) error {
	if cfg.ReplicaTimeout < 1 {
		return cerrors.New(cerrors.InvalidArgument, "configuration.replicaTimeout is required and must be at least 1.")
	}

	switch cfg.TriggerType {
	case "", TriggerManual:
		cfg.TriggerType = TriggerManual

		if cfg.ManualTriggerConfig == nil {
			cfg.ManualTriggerConfig = &driver.JobReplicas{}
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
			cfg.EventTriggerConfig = &driver.JobEvent{}
		}

		defaultEvent(cfg.EventTriggerConfig)
	default:
		return cerrors.Newf(cerrors.InvalidArgument,
			"configuration.triggerType %q is not one of Manual, Schedule, Event.", cfg.TriggerType)
	}

	return nil
}

func defaultReplicas(r *driver.JobReplicas) {
	setDefault(&r.ReplicaCompletionCount, defaultJobReplicas)
	setDefault(&r.Parallelism, defaultJobReplicas)
}

func defaultEvent(e *driver.JobEvent) {
	defaultReplicas(&e.JobReplicas)

	if e.Scale == nil {
		e.Scale = &driver.JobScale{}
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

func cloneJob(j *driver.Job) driver.Job {
	out := *j
	out.Tags = maps.Clone(j.Tags)
	out.UserAssignedIdentities = maps.Clone(j.UserAssignedIdentities)
	out.Configuration = cloneJobConfiguration(&j.Configuration)
	out.Template = cloneJobTemplate(&j.Template)

	return out
}

func cloneReplicas(r *driver.JobReplicas) driver.JobReplicas {
	return driver.JobReplicas{
		ReplicaCompletionCount: clonePtr(r.ReplicaCompletionCount), Parallelism: clonePtr(r.Parallelism),
	}
}

func cloneJobConfiguration(c *driver.JobConfiguration) driver.JobConfiguration {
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
		out.ScheduleTriggerConfig = &driver.JobSchedule{JobReplicas: cloneReplicas(&s.JobReplicas), CronExpression: s.CronExpression}
	}

	if e := c.EventTriggerConfig; e != nil {
		out.EventTriggerConfig = &driver.JobEvent{JobReplicas: cloneReplicas(&e.JobReplicas), Scale: cloneJobScale(e.Scale)}
	}

	return out
}

func cloneJobScale(s *driver.JobScale) *driver.JobScale {
	if s == nil {
		return nil
	}

	out := &driver.JobScale{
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

func cloneJobTemplate(t *driver.JobTemplate) driver.JobTemplate {
	out := driver.JobTemplate{
		Containers:     cloneJobContainers(t.Containers),
		InitContainers: cloneJobContainers(t.InitContainers),
		Volumes:        slices.Clone(t.Volumes),
	}

	for i := range out.Volumes {
		out.Volumes[i].Secrets = slices.Clone(t.Volumes[i].Secrets)
	}

	return out
}

func cloneJobContainers(in []driver.JobContainer) []driver.JobContainer {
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
