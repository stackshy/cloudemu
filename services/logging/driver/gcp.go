package driver

import (
	"context"
	"time"
)

// UniqueWriterIdentity as the WriterIdentity of a sink being created or
// updated, asks for a per-parent service account.
const UniqueWriterIdentity = "unique"

// LogSink is a Cloud Logging export sink (logging.projects.sinks). It selects
// entries with a filter and forwards them to a destination (a GCS bucket, BigQuery
// dataset, or Pub/Sub topic). It has no cross-provider equivalent, so it lives on
// the optional GCPLogging interface rather than the portable Logging interface.
type LogSink struct {
	Name            string
	Destination     string
	Filter          string
	Description     string
	Disabled        bool
	WriterIdentity  string
	IncludeChildren bool
	// InterceptChildren applies to organization and folder sinks only.
	InterceptChildren bool
	// Exclusions drop matching entries from this sink. The exclusions of the
	// _Default sink are the parent's logging.exclusions resources.
	Exclusions []LogExclusion
	// UsePartitionedTables is bigqueryOptions.usePartitionedTables.
	UsePartitionedTables bool
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

// LogExclusion is a filter that keeps matching entries out of a sink.
type LogExclusion struct {
	Name        string
	Description string
	Filter      string
	Disabled    bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ExclusionUpdate is a masked partial update of a LogExclusion.
type ExclusionUpdate struct {
	Description    string
	SetDescription bool
	Filter         string
	SetFilter      bool
	Disabled       bool
	SetDisabled    bool
}

// LogBasedMetric is a Cloud Logging log-based metric (logging.projects.metrics):
// a counter/distribution metric whose value is derived from matching log entries.
type LogBasedMetric struct {
	// UpdateID is the target metric ID when supplied separately from Name.
	// It is an input to UpdateLogMetric only.
	UpdateID       string `json:"-"`
	Name           string
	Description    string
	Filter         string
	ValueExtractor string
	MetricKind     string
	ValueType      string
	Unit           string
	DisplayName    string
	Disabled       bool
	BucketName     string
	// Labels are the metric descriptor's labels; LabelExtractors holds the
	// extractor expression of each.
	Labels          []MetricLabel
	LabelExtractors map[string]string
	// BucketOptions is required for a distribution metric.
	BucketOptions *MetricBucketOptions
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// MetricLabel is one label descriptor of a log-based metric.
type MetricLabel struct {
	Key         string
	ValueType   string
	Description string
}

// MetricBucketOptions is the histogram layout of a distribution metric. Exactly
// one of the three members is set.
type MetricBucketOptions struct {
	Linear      *LinearBuckets
	Exponential *ExponentialBuckets
	Explicit    *ExplicitBuckets
}

// LinearBuckets are NumFiniteBuckets buckets of equal Width from Offset.
type LinearBuckets struct {
	NumFiniteBuckets int
	Width            float64
	Offset           float64
}

// ExponentialBuckets grow by GrowthFactor from Scale.
type ExponentialBuckets struct {
	NumFiniteBuckets int
	GrowthFactor     float64
	Scale            float64
}

// ExplicitBuckets lists the bucket bounds.
type ExplicitBuckets struct {
	Bounds []float64
}

// BucketOperationService identifies the operation records of async log bucket calls.
// The prefix distinguishes them from Cloud Run and Cloud Functions on shared paths.
const (
	BucketOperationService = "logging"
	BucketOperationPrefix  = "logging-"
)

// LogBucket is a Cloud Logging bucket (logging.projects.locations.buckets): a
// retention container that log entries are stored in, either directly or via a
// sink's destination. Every project auto-provisions two special buckets in the
// "global" location, _Default and _Required, which can never be deleted;
// _Required additionally can never be modified at all. A bucket may be locked,
// which is a one-way transition: once locked, its retention period can only be
// increased (never reduced) and it cannot be deleted or unlocked. It has no
// cross-provider equivalent, so it lives on the optional GCPLogging interface
// rather than the portable Logging interface.
type LogBucket struct {
	Name           string
	Location       string
	Description    string
	RetentionDays  int32
	Locked         bool
	LifecycleState string

	AnalyticsEnabled bool
	RestrictedFields []string
	IndexConfigs     []LogIndexConfig
	// CMEKKeyName is cmekSettings.kmsKeyName.
	CMEKKeyName string

	CreatedAt time.Time
	UpdatedAt time.Time
}

// LogIndexConfig indexes one field of a log bucket.
type LogIndexConfig struct {
	FieldPath string
	Type      string
}

// LogView is a filtered view over a log bucket.
type LogView struct {
	Name        string
	Description string
	Filter      string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// SinkUpdate describes a partial update (PATCH) to an export sink's mutable
// fields. Each Set* flag mirrors whether the wire layer's updateMask named that
// field, so a field the caller did not name is left unchanged rather than reset
// to its Go zero value (a masked patch must never silently clear the sink's
// destination, filter, or description).
type SinkUpdate struct {
	Destination        string
	SetDestination     bool
	Filter             string
	SetFilter          bool
	Description        string
	SetDescription     bool
	Disabled           bool
	SetDisabled        bool
	IncludeChildren    bool
	SetIncludeChildren bool
	InterceptChildren  bool
	SetIntercept       bool
	Exclusions         []LogExclusion
	SetExclusions      bool
	UsePartitioned     bool
	SetUsePartitioned  bool
	// Unmasked is an update without an updateMask. It sets the destination, the
	// filter and includeChildren, whatever their Set flags say.
	Unmasked bool
	// WriterIdentity, when non-empty, requests a new writer identity:
	// UniqueWriterIdentity or a custom service account. Empty leaves the stored
	// identity unchanged.
	WriterIdentity string
}

// BucketUpdate describes a partial update (PATCH) to a log bucket's mutable
// fields. Each Set* flag mirrors whether the wire layer's updateMask (or, for a
// mask-less caller, a presence heuristic) named that field, so a field the
// caller did not intend to touch is left unchanged rather than reset to its
// Go zero value.
type BucketUpdate struct {
	Description      string
	SetDescription   bool
	RetentionDays    int32
	SetRetentionDays bool
	Locked           bool
	SetLocked        bool

	AnalyticsEnabled    bool
	SetAnalytics        bool
	RestrictedFields    []string
	SetRestrictedFields bool
	IndexConfigs        []LogIndexConfig
	SetIndexConfigs     bool
	CMEKKeyName         string
	SetCMEK             bool
}

// MonitoredResource identifies the resource that produced a log entry.
type MonitoredResource struct {
	Type   string
	Labels map[string]string
}

// GCPLogEntry is a Cloud Logging LogEntry.
type GCPLogEntry struct {
	LogName          string
	Resource         *MonitoredResource
	Timestamp        time.Time
	ReceiveTimestamp time.Time
	Severity         string
	InsertID         string
	Labels           map[string]string
	TextPayload      string
	TextPayloadSet   bool // distinguishes explicit empty text from an unset payload
	JSONPayload      map[string]any
	ProtoPayload     map[string]any
	HTTPRequest      map[string]any
	Operation        map[string]any
	SourceLocation   map[string]any
	Split            map[string]any
	Trace            string
	SpanID           string
	TraceSampled     bool
}

// WriteEntriesRequest is one entries:write call. LogName, Resource and Labels
// are the request-level defaults.
type WriteEntriesRequest struct {
	LogName        string
	Resource       *MonitoredResource
	Labels         map[string]string
	Entries        []GCPLogEntry
	PartialSuccess bool
	DryRun         bool
	// SizeBytes is the size of the encoded request.
	SizeBytes int
}

// ListEntriesRequest is one entries:list call.
type ListEntriesRequest struct {
	ResourceNames []string
	Filter        string
	OrderBy       string
	PageSize      int
	PageToken     string
}

// EntryFailures is the detail of the error WriteEntries returns for a
// partialSuccess request whose invalid entries were rejected. The error is one
// of the entry errors; Entries is keyed by the entry's index in the request.
type EntryFailures struct {
	Entries map[int]error
}

// GCPAuditSink is the Cloud Logging backend as the server reports requests to
// it. An audit entry is no call of the user, so it is not intercepted.
type GCPAuditSink interface {
	RecordAuditEntry(ctx context.Context, e *GCPLogEntry) error
}

// GCPLogging is an optional interface implemented by the GCP logging backend for
// Cloud Logging surfaces (entries, sinks, exclusions, log-based metrics,
// buckets, views) that have no portable, cross-provider equivalent. The Cloud
// Logging wire handler type-asserts for it; AWS and Azure backends do not
// implement it.
//
// A parent is a project id, or "organizations/{id}", "folders/{id}" or
// "billingAccounts/{id}".
type GCPLogging interface {
	WriteEntries(ctx context.Context, req *WriteEntriesRequest) error
	ListEntries(ctx context.Context, req *ListEntriesRequest) ([]GCPLogEntry, string, error)
	ListLogNames(ctx context.Context, parent string) ([]string, error)
	DeleteLog(ctx context.Context, parent, logID string) error

	CreateSink(ctx context.Context, parent string, sink *LogSink) (*LogSink, error)
	GetSink(ctx context.Context, parent, name string) (*LogSink, error)
	ListSinks(ctx context.Context, parent string) ([]LogSink, error)
	UpdateSink(ctx context.Context, parent, name string, update *SinkUpdate) (*LogSink, error)
	DeleteSink(ctx context.Context, parent, name string) error

	CreateExclusion(ctx context.Context, parent string, exclusion *LogExclusion) (*LogExclusion, error)
	GetExclusion(ctx context.Context, parent, name string) (*LogExclusion, error)
	ListExclusions(ctx context.Context, parent string) ([]LogExclusion, error)
	UpdateExclusion(ctx context.Context, parent, name string, update *ExclusionUpdate) (*LogExclusion, error)
	DeleteExclusion(ctx context.Context, parent, name string) error

	CreateLogMetric(ctx context.Context, project string, metric *LogBasedMetric) (*LogBasedMetric, error)
	GetLogMetric(ctx context.Context, project, name string) (*LogBasedMetric, error)
	ListLogMetrics(ctx context.Context, project string) ([]LogBasedMetric, error)
	UpdateLogMetric(ctx context.Context, project string, metric *LogBasedMetric) (*LogBasedMetric, error)
	DeleteLogMetric(ctx context.Context, project, name string) error

	CreateBucket(ctx context.Context, project, location string, bucket *LogBucket) (*LogBucket, error)
	CreateBucketAsync(ctx context.Context, project, location string, bucket *LogBucket) (*LogBucket, error)
	GetBucket(ctx context.Context, project, location, name string) (*LogBucket, error)
	ListBuckets(ctx context.Context, project, location string) ([]LogBucket, error)
	UpdateBucket(ctx context.Context, project, location, name string, update *BucketUpdate) (*LogBucket, error)
	UpdateBucketAsync(ctx context.Context, project, location, name string, update *BucketUpdate) (*LogBucket, error)
	DeleteBucket(ctx context.Context, project, location, name string) error

	CreateView(ctx context.Context, project, location, bucket string, view *LogView) (*LogView, error)
	GetView(ctx context.Context, project, location, bucket, name string) (*LogView, error)
	ListViews(ctx context.Context, project, location, bucket string) ([]LogView, error)
	// UpdateView changes the fields in mask, or every field when it is empty.
	UpdateView(ctx context.Context, project, location, bucket, name string, view *LogView, mask []string) (*LogView, error)
	DeleteView(ctx context.Context, project, location, bucket, name string) error
}
