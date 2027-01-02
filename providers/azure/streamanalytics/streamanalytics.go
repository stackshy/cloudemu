// Package streamanalytics provides an in-memory mock of Azure Stream Analytics
// (Microsoft.StreamAnalytics/streamingjobs), the ARM control plane only. It
// manages the streaming-job lifecycle (create/replace, get, patch, delete,
// list-by-group, list-by-subscription), the job start/stop/scale actions and
// their jobState state machine, and the nested transformation / inputs /
// outputs / functions child resources (create-or-replace, get, update, delete,
// list plus the test / RetrieveDefaultDefinition actions).
//
// The Stream Analytics data plane (the streaming query engine that ingests
// input events, evaluates the SQL query and writes to outputs) is out of
// scope; this surface is the management-plane resource provider only. No events
// are processed and no query is executed; a "running" job is a state label, not
// a live pipeline.
//
// Every service-minted field stays stable for the lifetime of the resource so
// infrastructure-as-code tools (Terraform's azurerm_stream_analytics_job and
// its child resources) see no drift on re-plan:
//   - job jobId (a computed GUID), provisioningState ("Succeeded"), createdDate
//     and etag, minted once at create and byte-stable across every read/patch.
//   - jobState, driven only by the start/stop/scale actions.
//   - child etag and the child's stamped resource id, minted once at create.
//
// The input/output/function datasource, serialization and binding blocks are
// stored as raw JSON and round-trip verbatim, so a caller reads back exactly
// the type discriminator and properties it sent without the mock enumerating
// every datasource subtype.
package streamanalytics

import (
	"context"
	"maps"
	"sort"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/streamanalytics/driver"
)

const (
	// stateSucceeded is the terminal provisioningState a synchronous ARM PUT
	// reaches immediately.
	stateSucceeded = "Succeeded"

	// JobStateCreated is the jobState a freshly created job carries, before any
	// start action.
	JobStateCreated = "Created"
	// JobStateRunning is the jobState a started job settles to.
	JobStateRunning = "Running"
	// JobStateStopped is the jobState a stopped job settles to.
	JobStateStopped = "Stopped"
	// JobStateFailed is a terminal error state a job may be restarted from.
	JobStateFailed = "Failed"
	// JobStateDegraded is a running-but-impaired state a job may be stopped from.
	JobStateDegraded = "Degraded"

	// skuStandard is the default streaming-job SKU real Azure assigns.
	skuStandard = "Standard"
	// defaultCompatibilityLevel is the compatibilityLevel real Azure defaults to.
	defaultCompatibilityLevel = "1.0"
	// defaultDataLocale is the dataLocale real Azure defaults to.
	defaultDataLocale = "en-US"
	// createdDateLayout is the RFC3339 form real Azure stamps createdDate in.
	createdDateLayout = "2006-01-02T15:04:05.000Z07:00"
)

// Mock is the in-memory backend for streaming jobs and their child resources.
type Mock struct {
	containers.Reporter

	mu       sync.RWMutex
	clock    config.Clock
	jobs     *memstore.Store[*driver.StreamingJob]
	children *memstore.Store[*driver.Child]

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates an empty Stream Analytics mock. The clock stamps a job's stable
// createdDate.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:   writes,
		clock:    opts.Clock,
		jobs:     memstore.New[*driver.StreamingJob](counted),
		children: memstore.New[*driver.Child](counted),
	}
}

// jobKey is the case-insensitive store key for a streaming job.
func jobKey(sub, rg, name string) string {
	return strings.ToLower(idgen.AzureID(sub, rg, driver.ProviderNamespace, driver.JobType, name))
}

// CreateOrUpdateJob creates a new streaming job or updates an existing one. The
// computed fields (jobId, provisioningState, jobState, createdDate, etag) are
// minted once at create and preserved across updates. Location is immutable in
// real Azure and is preserved on update. It returns the stored job and whether
// it was newly created.
func (m *Mock) CreateOrUpdateJob(
	_ context.Context, sub, rg, name, location string, in *driver.JobInput,
) (driver.StreamingJob, bool, error) {
	if err := validateJob(sub, rg, name, location, in); err != nil {
		return driver.StreamingJob{}, false, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	k := jobKey(sub, rg, name)

	existing, existed := m.jobs.Get(k)
	created := !existed

	var j driver.StreamingJob
	if existed {
		j = *existing
	} else {
		j = m.newJob(sub, rg, name, location)
	}

	applyJobIdentity(&j, in)
	applyJobPolicies(&j, in)
	m.jobs.Set(k, &j)

	return cloneJob(&j), created, nil
}

// newJob seeds a fresh job with its immutable identity, ARM defaults and its
// computed, stable fields. The jobId derives deterministically from the
// resource id so it is stable yet distinct per job.
func (m *Mock) newJob(sub, rg, name, location string) driver.StreamingJob {
	id := jobKey(sub, rg, name)

	return driver.StreamingJob{
		Subscription:       sub,
		ResourceGroup:      rg,
		Name:               name,
		Location:           location,
		SkuName:            skuStandard,
		CompatibilityLevel: defaultCompatibilityLevel,
		DataLocale:         defaultDataLocale,
		JobID:              idgen.SyntheticGUID("streamanalytics/jobid/" + id),
		ProvisioningState:  stateSucceeded,
		JobState:           JobStateCreated,
		CreatedDate:        m.clock.Now().UTC().Format(createdDateLayout),
		Etag:               idgen.SyntheticGUID("streamanalytics/etag/" + id),
	}
}

// GetJob returns the job, or a NotFound error.
func (m *Mock) GetJob(_ context.Context, sub, rg, name string) (driver.StreamingJob, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	j, ok := m.jobs.Get(jobKey(sub, rg, name))
	if !ok {
		return driver.StreamingJob{}, cerrors.Newf(cerrors.NotFound, "streaming job %q not found", name)
	}

	return cloneJob(j), nil
}

// DeleteJob removes the job and cascades to every child resource under it,
// reporting whether the job existed.
func (m *Mock) DeleteJob(ctx context.Context, sub, rg, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.StreamAnalytics/streamingjobs", name)

	m.mu.Lock()
	defer m.mu.Unlock()

	existed := m.jobs.Delete(jobKey(sub, rg, name))

	prefix := jobKey(sub, rg, name) + "/"
	for ck := range m.children.All() {
		if strings.HasPrefix(ck, prefix) {
			m.children.Delete(ck)
		}
	}

	return existed, nil
}

// ListJobsByResourceGroup returns every job in the group, sorted by name.
func (m *Mock) ListJobsByResourceGroup(_ context.Context, sub, rg string) ([]driver.StreamingJob, error) {
	return m.filterJobs(func(j *driver.StreamingJob) bool {
		return strings.EqualFold(j.Subscription, sub) && strings.EqualFold(j.ResourceGroup, rg)
	}), nil
}

// ListJobsBySubscription returns every job in the subscription, sorted by name.
func (m *Mock) ListJobsBySubscription(_ context.Context, sub string) ([]driver.StreamingJob, error) {
	return m.filterJobs(func(j *driver.StreamingJob) bool {
		return strings.EqualFold(j.Subscription, sub)
	}), nil
}

// DiscoverJobs returns every stored job, for the inventory walk.
func (m *Mock) DiscoverJobs(_ context.Context) ([]driver.StreamingJob, error) {
	return m.filterJobs(func(*driver.StreamingJob) bool { return true }), nil
}

// JobExists reports whether the named job is stored, without cloning it.
func (m *Mock) JobExists(_ context.Context, sub, rg, name string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.jobs.Has(jobKey(sub, rg, name))
}

// Purge deletes every job and child under sub/rg, so a
// resource-group delete cascades into its Stream Analytics resources.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for k, j := range m.jobs.All() {
		if strings.EqualFold(j.Subscription, in.Subscription) && strings.EqualFold(j.ResourceGroup, in.ResourceGroup) {
			m.jobs.Delete(k)
		}
	}

	for k, c := range m.children.All() {
		if strings.EqualFold(c.Subscription, in.Subscription) && strings.EqualFold(c.ResourceGroup, in.ResourceGroup) {
			m.children.Delete(k)
		}
	}

	return nil
}

// filterJobs returns the jobs matching pred, sorted by name.
func (m *Mock) filterJobs(pred func(*driver.StreamingJob) bool) []driver.StreamingJob {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []driver.StreamingJob

	for _, j := range m.jobs.All() {
		if pred(j) {
			out = append(out, cloneJob(j))
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// applyJobIdentity overlays the identity/sku request fields onto j, leaving the
// immutable location and computed fields untouched. A nil pointer/map means
// "not supplied": the stored (or default) value is preserved, so a PATCH merges
// only what it names. A non-nil tags map replaces the whole set, matching ARM
// resource-level PATCH tags semantics.
func applyJobIdentity(j *driver.StreamingJob, in *driver.JobInput) {
	if in.Tags != nil {
		j.Tags = maps.Clone(in.Tags)
	}

	if in.SkuName != nil && *in.SkuName != "" {
		j.SkuName = *in.SkuName
	}

	if in.DataLocale != nil {
		j.DataLocale = *in.DataLocale
	}

	if in.CompatibilityLevel != nil && *in.CompatibilityLevel != "" {
		j.CompatibilityLevel = *in.CompatibilityLevel
	}

	if in.JobType != nil {
		j.JobType = *in.JobType
	}

	if j.SkuName == "" {
		j.SkuName = skuStandard
	}
}

// applyJobPolicies overlays the event-ordering / output-error policy request
// fields onto j. The int-pointer fields let an explicit 0 round-trip while a
// nil preserves the stored value.
func applyJobPolicies(j *driver.StreamingJob, in *driver.JobInput) {
	if in.EventsOutOfOrderPolicy != nil {
		j.EventsOutOfOrderPolicy = *in.EventsOutOfOrderPolicy
	}

	if in.OutputErrorPolicy != nil {
		j.OutputErrorPolicy = *in.OutputErrorPolicy
	}

	if in.EventsOutOfOrderMaxDelayInSeconds != nil {
		v := *in.EventsOutOfOrderMaxDelayInSeconds
		j.EventsOutOfOrderMaxDelayInSeconds = &v
	}

	if in.EventsLateArrivalMaxDelayInSeconds != nil {
		v := *in.EventsLateArrivalMaxDelayInSeconds
		j.EventsLateArrivalMaxDelayInSeconds = &v
	}

	if in.OutputStartMode != nil {
		j.OutputStartMode = *in.OutputStartMode
	}

	if in.OutputStartTime != nil {
		j.OutputStartTime = *in.OutputStartTime
	}
}

// validateJob rejects a job create/update with missing required fields or
// settings Azure refuses: the SKU is Standard, jobType is Cloud or Edge,
// compatibilityLevel is 1.0, 1.1 or 1.2, the policies are fixed lists, the
// late-arrival delay is -1 to 1814399 and the out-of-order delay 0 to 599.
func validateJob(sub, rg, name, location string, in *driver.JobInput) error {
	switch {
	case sub == "":
		return cerrors.New(cerrors.InvalidArgument, "subscription is required")
	case rg == "":
		return cerrors.New(cerrors.InvalidArgument, "resource group is required")
	case name == "":
		return cerrors.New(cerrors.InvalidArgument, "job name is required")
	case location == "":
		return cerrors.New(cerrors.InvalidArgument, "location is required")
	case in == nil:
		return nil
	case in.SkuName != nil && *in.SkuName != "Standard":
		return cerrors.Newf(cerrors.InvalidArgument, "sku %q is not valid: only Standard", *in.SkuName)
	case in.JobType != nil && *in.JobType != "Cloud" && *in.JobType != "Edge":
		return cerrors.Newf(cerrors.InvalidArgument, "jobType %q is not valid: Cloud or Edge", *in.JobType)
	case in.CompatibilityLevel != nil && !oneOf(*in.CompatibilityLevel, "1.0", "1.1", "1.2"):
		return cerrors.Newf(cerrors.InvalidArgument,
			"compatibilityLevel %q is not valid: 1.0, 1.1 or 1.2", *in.CompatibilityLevel)
	case in.EventsOutOfOrderPolicy != nil && !oneOf(*in.EventsOutOfOrderPolicy, "Adjust", "Drop"):
		return cerrors.Newf(cerrors.InvalidArgument,
			"eventsOutOfOrderPolicy %q is not valid: Adjust or Drop", *in.EventsOutOfOrderPolicy)
	case in.OutputErrorPolicy != nil && !oneOf(*in.OutputErrorPolicy, "Drop", "Stop"):
		return cerrors.Newf(cerrors.InvalidArgument,
			"outputErrorPolicy %q is not valid: Drop or Stop", *in.OutputErrorPolicy)
	case in.EventsLateArrivalMaxDelayInSeconds != nil &&
		(*in.EventsLateArrivalMaxDelayInSeconds < -1 || *in.EventsLateArrivalMaxDelayInSeconds > 1814399):
		return cerrors.New(cerrors.InvalidArgument,
			"eventsLateArrivalMaxDelayInSeconds must be -1 to 1814399")
	case in.EventsOutOfOrderMaxDelayInSeconds != nil &&
		(*in.EventsOutOfOrderMaxDelayInSeconds < 0 || *in.EventsOutOfOrderMaxDelayInSeconds > 599):
		return cerrors.New(cerrors.InvalidArgument,
			"eventsOutOfOrderMaxDelayInSeconds must be 0 to 599")
	default:
		return nil
	}
}

func oneOf(v string, allowed ...string) bool {
	for _, a := range allowed {
		if v == a {
			return true
		}
	}

	return false
}

// cloneJob deep-copies a stored job so callers never alias the backing store.
func cloneJob(j *driver.StreamingJob) driver.StreamingJob {
	out := *j
	out.Tags = maps.Clone(j.Tags)
	out.EventsOutOfOrderMaxDelayInSeconds = cloneIntPtr(j.EventsOutOfOrderMaxDelayInSeconds)
	out.EventsLateArrivalMaxDelayInSeconds = cloneIntPtr(j.EventsLateArrivalMaxDelayInSeconds)

	return out
}

// cloneIntPtr returns a fresh pointer to a copy of *p, or nil, so a cloned job
// never aliases a stored int field.
func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}

	v := *p

	return &v
}
