// Package driver defines the minimal interface an in-memory GCP Cloud Scheduler
// backend must implement. Cloud Scheduler is GCP-only, so there is a single
// provider implementation (providers/gcp/scheduler) rather than the usual three;
// the interface still lives here so the wire handler (server/gcp/scheduler)
// depends on an abstraction rather than the concrete mock.
//
// Scope is the job control plane: create/get/list/patch/delete plus the
// pause/resume/run custom verbs. A Job stores a cron schedule and exactly one
// target (HTTP, Pub/Sub, or App Engine); actually firing the job (HTTP
// delivery, Pub/Sub publish, App Engine routing, OAuth/OIDC token minting) is
// out of scope. The target config (including token config) is stored and echoed
// verbatim so it round-trips, but it is never dispatched.
package driver

import (
	"context"
	"time"
)

// Job state enum names (google.cloud.scheduler.v1.Job.State). State is
// output-only: a job is ENABLED on create and toggled by the pause/resume verbs.
const (
	StateUnspecified = "STATE_UNSPECIFIED"
	StateEnabled     = "ENABLED"
	StatePaused      = "PAUSED"
	StateDisabled    = "DISABLED"
	StateUpdateFail  = "UPDATE_FAILED"
)

// Scheduler is the control-plane surface for Cloud Scheduler jobs. Names are
// fully-qualified resource names (projects/{p}/locations/{l}/jobs/{j}); ListJobs
// takes the parent (projects/{p}/locations/{l}).
//
//cloudemu:primary
type Scheduler interface {
	// CreateJob stores a job. cfg.Name is the full resource name; the job is
	// created ENABLED with retry/attemptDeadline defaults filled in.
	CreateJob(ctx context.Context, cfg JobConfig) (*Job, error)

	// GetJob returns a job by its full resource name.
	GetJob(ctx context.Context, name string) (*Job, error)

	// ListJobs returns every job under the given parent
	// (projects/{p}/locations/{l}), in deterministic name order.
	ListJobs(ctx context.Context, parent string) ([]Job, error)

	// PatchJob applies a field-mask update to an existing job and returns it.
	// Only the fields named in mask are replaced, and a nested path
	// (httpTarget.uri) leaves its sibling fields untouched. An empty mask or "*"
	// replaces every field. A path that names no Job field is InvalidArgument.
	PatchJob(ctx context.Context, cfg JobConfig, mask []string) (*Job, error)

	// DeleteJob removes a job by its full resource name.
	DeleteJob(ctx context.Context, name string) error

	// PauseJob transitions an ENABLED job to PAUSED and returns it.
	// A job in any other state is a FailedPrecondition.
	PauseJob(ctx context.Context, name string) (*Job, error)

	// ResumeJob transitions a PAUSED job to ENABLED and returns it.
	// An ENABLED job is returned unchanged; any other state is a
	// FailedPrecondition.
	ResumeJob(ctx context.Context, name string) (*Job, error)

	// RunJob force-runs a job now. Dispatch is out of scope, so this records the
	// attempt time and an OK Status for the attempt.
	RunJob(ctx context.Context, name string) (*Job, error)
}

// Job is a stored Cloud Scheduler job. Exactly one of HTTPTarget, PubsubTarget,
// AppEngineHTTPTarget is set.
type Job struct {
	Name        string
	Description string
	Schedule    string
	TimeZone    string

	HTTPTarget          *HTTPTarget
	PubsubTarget        *PubsubTarget
	AppEngineHTTPTarget *AppEngineHTTPTarget

	RetryConfig     *RetryConfig
	AttemptDeadline string
	State           string

	// ScheduleTime is the next time the job fires according to its schedule
	// and time zone. It is output-only and set only while the job is ENABLED.
	ScheduleTime    time.Time
	LastAttemptTime time.Time
	UserUpdateTime  time.Time

	// Status is the result of the last attempted execution, nil until the job
	// has been attempted. Output-only.
	Status *Status
}

// Status is the google.rpc.Status of a job's last attempt. Code 0 is OK.
type Status struct {
	Code    int32
	Message string
}

// HTTPTarget is an HTTP request target. Body is raw bytes (base64 on the wire).
type HTTPTarget struct {
	URI        string
	HTTPMethod string
	Headers    map[string]string
	Body       []byte
	OAuthToken *OAuthToken
	OidcToken  *OidcToken
}

// OAuthToken is the OAuth token config for an HTTP target. Stored and echoed
// only; never minted.
type OAuthToken struct {
	ServiceAccountEmail string
	Scope               string
}

// OidcToken is the OIDC token config for an HTTP target. Stored and echoed
// only; never minted.
type OidcToken struct {
	ServiceAccountEmail string
	Audience            string
}

// PubsubTarget is a Pub/Sub publish target. Data is raw bytes (base64 on the
// wire).
type PubsubTarget struct {
	TopicName  string
	Data       []byte
	Attributes map[string]string
}

// AppEngineHTTPTarget is an App Engine request target. Body is raw bytes
// (base64 on the wire).
type AppEngineHTTPTarget struct {
	HTTPMethod       string
	AppEngineRouting *AppEngineRouting
	RelativeURI      string
	Headers          map[string]string
	Body             []byte
}

// AppEngineRouting selects the App Engine service/version/instance a target
// dispatches to.
type AppEngineRouting struct {
	Service  string
	Version  string
	Instance string
	Host     string
}

// RetryConfig is the retry policy for a job's execution attempts.
type RetryConfig struct {
	RetryCount         int32
	MaxRetryDuration   string
	MinBackoffDuration string
	MaxBackoffDuration string
	MaxDoublings       int32
}

// JobConfig is the input to CreateJob/PatchJob. It mirrors the mutable subset
// of Job (state and the output-only timestamps are managed by the backend).
type JobConfig struct {
	Name        string
	Description string
	Schedule    string
	TimeZone    string

	HTTPTarget          *HTTPTarget
	PubsubTarget        *PubsubTarget
	AppEngineHTTPTarget *AppEngineHTTPTarget

	RetryConfig     *RetryConfig
	AttemptDeadline string
}
