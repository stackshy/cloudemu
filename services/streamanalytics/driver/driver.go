// Package driver defines the contract for Azure Stream Analytics
// (Microsoft.StreamAnalytics/streamingjobs): streaming jobs, their lifecycle and
// their inputs, outputs, functions and transformation.
//
// The contract is the ARM control plane; no query runs. Stream Analytics is
// Azure-only, so AWS and GCP have no counterpart. A get, a create or a list
// under a missing job returns NotFound. A delete reports whether the resource
// existed, because ARM answers the delete of an absent resource with success.
package driver

import (
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// ProviderNamespace is the ARM provider namespace.
	ProviderNamespace = "Microsoft.StreamAnalytics"
	// JobType is the ARM streaming-job resource type segment.
	JobType = "streamingjobs"
)

// StreamAnalytics manages the streaming jobs and their child resources.
//
//cloudemu:primary
type StreamAnalytics interface {
	// CreateOrUpdateJob creates a new streaming job or updates an existing one.
	// Computed fields (jobId, provisioningState, jobState, createdDate, etag) are
	// minted once at create and preserved across updates. Location is immutable in
	// real Azure and is preserved on update. It returns the stored job and whether
	// it was newly created.
	CreateOrUpdateJob(
		ctx context.Context, sub, rg, name, location string, in *JobInput,
	) (StreamingJob, bool, error)
	// GetJob returns the job, or a NotFound error.
	GetJob(ctx context.Context, sub, rg, name string) (StreamingJob, error)
	// DeleteJob removes the job and cascades to every child resource under it, reporting whether the job existed.
	DeleteJob(ctx context.Context, sub, rg, name string) (bool, error)
	// ListJobsByResourceGroup returns every job in the group, sorted by name.
	ListJobsByResourceGroup(ctx context.Context, sub, rg string) ([]StreamingJob, error)
	// ListJobsBySubscription returns every job in the subscription, sorted by name.
	ListJobsBySubscription(ctx context.Context, sub string) ([]StreamingJob, error)
	// JobChildren returns every child of a job across all kinds, sorted by kind, then name.
	JobChildren(ctx context.Context, sub, rg, job string) ([]Child, error)
	// StartJob transitions a job into the Running state.
	// In the synchronous emulator model the job settles to Running immediately
	// (real Azure runs this as a long-running Starting -> Running transition). A
	// start is legal only from Created, Stopped or Failed; starting a job that is
	// already Running (or mid-transition) is rejected with a FailedPrecondition,
	// which the wire layer maps to the 409 real ARM returns. outputStartMode /
	// outputStartTime are recorded on the job so a subsequent read reflects the
	// start parameters.
	StartJob(ctx context.Context, sub, rg, name, outputStartMode, outputStartTime string) (StreamingJob, error)
	// StopJob transitions a running job into the Stopped state.
	// In the synchronous emulator model the job settles to Stopped immediately
	// (real Azure runs this as a long-running Stopping -> Stopped transition). A
	// stop is legal only from Running or Degraded; stopping a job that is already
	// Stopped or still in Created is rejected with a FailedPrecondition, which the
	// wire layer maps to the 409 real ARM returns.
	StopJob(ctx context.Context, sub, rg, name string) (StreamingJob, error)
	// ScaleJob adjusts the streaming units of a running job's transformation.
	// Real Azure runs this as a long-running Scaling transition; the emulator
	// settles it immediately, leaving the job Running. Scaling is legal only from
	// Running or Degraded. A missing transformation is tolerated: the scale is a
	// no-op on the job's state and returns the job unchanged.
	ScaleJob(ctx context.Context, sub, rg, name string, streamingUnits *int) (StreamingJob, error)
	// CreateOrUpdateChild creates or updates a transformation/input/output/function under its parent job.
	// The parent job must exist: otherwise it returns a NotFound error. The etag
	// is minted once at create and preserved across updates. It returns the stored
	// child and whether it was newly created.
	CreateOrUpdateChild(
		ctx context.Context, sub, rg, job, kind, name string, properties json.RawMessage,
	) (Child, bool, error)
	// UpdateChild changes the properties the caller names and keeps the others, at every depth.
	// A nested object merges, a list is replaced as a whole and a null changes
	// nothing. An object that changes its type loses the properties of the old
	// type. The etag stays. A missing child is a NotFound error.
	UpdateChild(
		ctx context.Context, sub, rg, job, kind, name string, properties json.RawMessage,
	) (Child, error)
	// GetChild returns the named child, or a NotFound error.
	GetChild(ctx context.Context, sub, rg, job, kind, name string) (Child, error)
	// DeleteChild removes the named child, reporting whether it existed.
	DeleteChild(ctx context.Context, sub, rg, job, kind, name string) (bool, error)
	// ListChildren returns every child of the given kind under a job, sorted by name.
	ListChildren(ctx context.Context, sub, rg, job, kind string) ([]Child, error)
	// TestChild reports the datasource test status for a child.
	// The emulator has no live datasource to probe, so a stored child always tests
	// successfully; a missing child is a NotFound.
	TestChild(ctx context.Context, sub, rg, job, kind, name string) (string, error)
}

// StreamingJob is a stored Microsoft.StreamAnalytics/streamingjobs resource.
// Subscription, ResourceGroup and Name preserve the caller's casing; the
// computed fields are minted at create and never regenerated on a read.
type StreamingJob struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`

	SkuName                            string `json:"skuName"`
	EventsOutOfOrderPolicy             string `json:"eventsOutOfOrderPolicy,omitempty"`
	OutputErrorPolicy                  string `json:"outputErrorPolicy,omitempty"`
	EventsOutOfOrderMaxDelayInSeconds  *int   `json:"eventsOutOfOrderMaxDelayInSeconds,omitempty"`
	EventsLateArrivalMaxDelayInSeconds *int   `json:"eventsLateArrivalMaxDelayInSeconds,omitempty"`
	DataLocale                         string `json:"dataLocale,omitempty"`
	CompatibilityLevel                 string `json:"compatibilityLevel,omitempty"`
	JobType                            string `json:"jobType,omitempty"`
	OutputStartMode                    string `json:"outputStartMode,omitempty"`
	OutputStartTime                    string `json:"outputStartTime,omitempty"`

	// Computed, stable fields.
	JobID             string `json:"jobId"`
	ProvisioningState string `json:"provisioningState"`
	JobState          string `json:"jobState"`
	CreatedDate       string `json:"createdDate"`
	Etag              string `json:"etag"`
}

// ARMID returns the fully-qualified ARM resource id of the job.
func (j *StreamingJob) ARMID() string {
	return idgen.AzureID(j.Subscription, j.ResourceGroup, ProviderNamespace, JobType, j.Name)
}

// JobInput carries the mutable fields of a job create/update request. Pointer
// fields distinguish "not supplied" (nil, preserve existing) from an explicit
// value, so a PATCH overlays only what it names while a create seeds defaults.
type JobInput struct {
	Tags                               map[string]string
	SkuName                            *string
	EventsOutOfOrderPolicy             *string
	OutputErrorPolicy                  *string
	EventsOutOfOrderMaxDelayInSeconds  *int
	EventsLateArrivalMaxDelayInSeconds *int
	DataLocale                         *string
	CompatibilityLevel                 *string
	JobType                            *string
	OutputStartMode                    *string
	OutputStartTime                    *string
}
