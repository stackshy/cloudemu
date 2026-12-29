package driver

import (
	"context"
	"time"
)

// Log group classes CloudWatch Logs accepts on CreateLogGroup. A group's class
// is fixed at creation; no API changes it afterwards.
const (
	LogGroupClassStandard         = "STANDARD"
	LogGroupClassInfrequentAccess = "INFREQUENT_ACCESS"
	LogGroupClassDelivery         = "DELIVERY"
)

// AWSLogGroupOptions carries the CreateLogGroup fields that only CloudWatch
// Logs has: the KMS key that encrypts ingested events and the log group class.
type AWSLogGroupOptions struct {
	KmsKeyID      string
	LogGroupClass string
}

// DataProtectionStatusActivated is the DescribeLogGroups dataProtectionStatus
// of a log group that has a data protection policy.
const DataProtectionStatusActivated = "ACTIVATED"

// AWSLogGroup is a log group with its CloudWatch Logs-only attributes.
// DataProtectionStatus is empty when the group has no data protection policy.
type AWSLogGroup struct {
	LogGroupInfo
	KmsKeyID             string
	LogGroupClass        string
	DataProtectionStatus string
	MetricFilterCount    int
}

// LogGroupTagFilter matches log groups that carry Key with any of Values (or
// any value when Values is empty).
type LogGroupTagFilter struct {
	Key    string
	Values []string
}

// ListLogGroupsFilter narrows ListAWSLogGroups. Every non-zero field must
// match. NamePattern uses the ListLogGroups logGroupNamePattern syntax.
type ListLogGroupsFilter struct {
	NamePattern   string
	LogGroupClass string
	Tags          []LogGroupTagFilter
	// PageSize is the page size the caller asked for, 0 for the default. It is
	// checked here; the caller cuts the pages.
	PageSize int
}

// RejectedLogEventsInfo reports which events of a PutLogEvents batch were
// dropped. Each index is nil when no event fell in that category. The "end"
// indexes are exclusive ends of a rejected prefix; TooNewLogEventStartIndex is
// the first index of a rejected suffix.
type RejectedLogEventsInfo struct {
	TooOldLogEventEndIndex   *int
	ExpiredLogEventEndIndex  *int
	TooNewLogEventStartIndex *int
}

// PutLogEventsResult is the CloudWatch Logs PutLogEvents response.
type PutLogEventsResult struct {
	NextSequenceToken string
	// Rejected is nil when every event in the batch was accepted.
	Rejected *RejectedLogEventsInfo
}

// MetricFilterMatch is one TestMetricFilter result: a sample message the
// pattern matched, its 0-based position, and the values the pattern extracts.
type MetricFilterMatch struct {
	EventNumber     int64
	EventMessage    string
	ExtractedValues map[string]string
}

// DescribeMetricFiltersInput narrows DescribeAWSMetricFilters. LogGroup is
// optional (empty lists every log group); FilterNamePrefix only applies with
// a LogGroup; MetricName and MetricNamespace must be given together.
type DescribeMetricFiltersInput struct {
	LogGroup         string
	FilterNamePrefix string
	MetricName       string
	MetricNamespace  string
	// PageSize is the page size the caller asked for, 0 for the default. It is
	// checked here; the caller cuts the pages.
	PageSize int
}

// Logs Insights query statuses.
const (
	QueryStatusRunning   = "Running"
	QueryStatusComplete  = "Complete"
	QueryStatusCancelled = "Cancelled" //nolint:misspell // the API's status value is spelled this way.
	QueryStatusTimeout   = "Timeout"
)

// StartQueryInput is a Logs Insights StartQuery request. Exactly one of
// LogGroupName, LogGroupNames or LogGroupIdentifiers (names or ARNs) is set.
type StartQueryInput struct {
	LogGroupName        string
	LogGroupNames       []string
	LogGroupIdentifiers []string
	StartTime, EndTime  time.Time
	QueryString         string
	QueryLanguage       string
	// Limit caps the rows returned; zero means the default.
	Limit int
}

// QueryResultField is one field/value pair of a query result row.
type QueryResultField struct{ Field, Value string }

// QueryStatistics are a query's scan and match counts.
type QueryStatistics struct {
	RecordsMatched   float64
	RecordsScanned   float64
	BytesScanned     float64
	LogGroupsScanned float64
}

// QueryResults is a GetQueryResults response.
type QueryResults struct {
	Status        string
	QueryLanguage string
	EncryptionKey string
	Results       [][]QueryResultField
	Statistics    QueryStatistics
}

// QueryInfo describes a query for DescribeQueries.
type QueryInfo struct {
	QueryID       string
	QueryString   string
	QueryLanguage string
	Status        string
	LogGroupName  string
	CreateTime    time.Time
	// QueryDuration is how long the query ran, in milliseconds.
	QueryDuration int64
	BytesScanned  float64
}

// DescribeQueriesInput narrows DescribeQueries; empty fields match all.
type DescribeQueriesInput struct {
	LogGroupName, Status, QueryLanguage string
	// PageSize is the page size the caller asked for, 0 for the default. It is
	// checked here; the caller cuts the pages.
	PageSize int
}

// LogGroupField is a field GetLogGroupFields found and the share of events
// (0-100) that carry it.
type LogGroupField struct {
	Name    string
	Percent int
}

// ReasonMalformedQuery is an InvalidArgument for a query string that does not
// compile.
const ReasonMalformedQuery = "MalformedQuery"

// QueryCompileError is the detail of a ReasonMalformedQuery error: the character
// offsets of the offending text.
type QueryCompileError struct {
	Start, End int
}

// Export task status codes.
const (
	ExportTaskPending   = "PENDING"
	ExportTaskRunning   = "RUNNING"
	ExportTaskCompleted = "COMPLETED"
	ExportTaskCancelled = "CANCELLED" //nolint:misspell // the API's status value is spelled this way.
	ExportTaskFailed    = "FAILED"
)

// CreateExportTaskInput is a CreateExportTask request. From and To bound the
// event timestamps exported, both inclusive.
type CreateExportTaskInput struct {
	TaskName            string
	LogGroupName        string
	LogStreamNamePrefix string
	From, To            time.Time
	Destination         string
	DestinationPrefix   string
}

// ExportTask describes an export task for DescribeExportTasks.
// CompletionTime is zero until the task reaches a terminal status.
type ExportTask struct {
	TaskID            string
	TaskName          string
	LogGroupName      string
	From, To          time.Time
	Destination       string
	DestinationPrefix string
	StatusCode        string
	StatusMessage     string
	CreationTime      time.Time
	CompletionTime    time.Time
}

// DescribeExportTasksInput narrows DescribeExportTasks; empty fields match all.
type DescribeExportTasksInput struct {
	TaskID, StatusCode string
	// PageSize is the page size the caller asked for, 0 for the default. It is
	// checked here; the caller cuts the pages.
	PageSize int
}

// DataProtectionPolicy is a log group's data protection policy. Document is
// empty, and LastUpdatedTime zero, when the group has no policy.
type DataProtectionPolicy struct {
	LogGroupIdentifier string
	Document           string
	LastUpdatedTime    time.Time
}

// Account policy types and the only account policy scope.
const (
	AccountPolicyDataProtection     = "DATA_PROTECTION_POLICY"
	AccountPolicySubscriptionFilter = "SUBSCRIPTION_FILTER_POLICY"
	AccountPolicyFieldIndex         = "FIELD_INDEX_POLICY"
	AccountPolicyTransformer        = "TRANSFORMER_POLICY"
	AccountPolicyMetricExtraction   = "METRIC_EXTRACTION_POLICY"
	AccountPolicyScopeAll           = "ALL"
)

// PutAccountPolicyInput is a PutAccountPolicy request. An empty Scope means ALL.
type PutAccountPolicyInput struct {
	PolicyName        string
	PolicyType        string
	PolicyDocument    string
	Scope             string
	SelectionCriteria string
}

// AccountPolicy is an account-level policy. A policy is identified by its
// type and name.
type AccountPolicy struct {
	AccountID         string
	PolicyName        string
	PolicyType        string
	PolicyDocument    string
	Scope             string
	SelectionCriteria string
	LastUpdatedTime   time.Time
}

// DescribeAccountPoliciesInput narrows DescribeAccountPolicies. PolicyType is
// required; PolicyName and AccountIdentifiers are optional filters.
type DescribeAccountPoliciesInput struct {
	PolicyType         string
	PolicyName         string
	AccountIdentifiers []string
}

// StartLiveTailInput is a StartLiveTail request. LogGroupIdentifiers are log
// group ARNs. LogStreamNames and LogStreamNamePrefixes are mutually exclusive
// and need exactly one log group.
type StartLiveTailInput struct {
	LogGroupIdentifiers   []string
	LogStreamNames        []string
	LogStreamNamePrefixes []string
	LogEventFilterPattern string
}

// LiveTailEvent is one log event a Live Tail session delivers.
type LiveTailEvent struct {
	LogGroupIdentifier string
	LogStreamName      string
	Message            string
	Timestamp          time.Time
	IngestionTime      time.Time
}

// LiveTailUpdate is one sessionUpdate: the events ingested since the previous
// update. Sampled is set when more events matched than one update carries.
type LiveTailUpdate struct {
	Results []LiveTailEvent
	Sampled bool
}

// LiveTailSession is a running Live Tail session. Updates delivers one update
// per interval and is closed when the session ends: on Close, when the
// StartLiveTail context ends, or on timeout, after which TimedOut reports
// true.
type LiveTailSession interface {
	SessionID() string
	Updates() <-chan LiveTailUpdate
	TimedOut() bool
	Close()
}

// AWSLogging is an optional interface implemented by the AWS CloudWatch Logs
// backend for operations with no cross-provider equivalent. The CloudWatch
// Logs wire handler type-asserts for it; Azure, GCP and OCI backends do not
// implement it.
type AWSLogging interface {
	CreateAWSLogGroup(ctx context.Context, cfg *LogGroupConfig, opts AWSLogGroupOptions) (*AWSLogGroup, error)
	ListAWSLogGroups(ctx context.Context, filter ListLogGroupsFilter) ([]AWSLogGroup, error)

	PutRetentionPolicy(ctx context.Context, logGroup string, retentionDays int) error
	DeleteRetentionPolicy(ctx context.Context, logGroup string) error

	PutLogEventsWithResult(ctx context.Context, logGroup, stream string, events []LogEvent) (*PutLogEventsResult, error)

	// AssociateKmsKey and DisassociateKmsKey target exactly one of a log group
	// name or a resource identifier (a log group ARN, or the account's
	// query-result ARN).
	AssociateKmsKey(ctx context.Context, logGroup, resourceIdentifier, kmsKeyID string) error
	DisassociateKmsKey(ctx context.Context, logGroup, resourceIdentifier string) error

	// DescribeAWSMetricFilters lists metric filters, sorted by filter name.
	DescribeAWSMetricFilters(ctx context.Context, input DescribeMetricFiltersInput) ([]MetricFilterInfo, error)

	// Logs Insights. A query is Running until its first GetQueryResults,
	// which runs it. StartQuery returns a ReasonMalformedQuery error for a query
	// string that does not compile.
	StartQuery(ctx context.Context, input *StartQueryInput) (string, error)
	GetQueryResults(ctx context.Context, queryID string) (*QueryResults, error)
	StopQuery(ctx context.Context, queryID string) error
	DescribeQueries(ctx context.Context, input DescribeQueriesInput) ([]QueryInfo, error)
	// GetLogRecord returns the masked record unless unmask is set.
	GetLogRecord(ctx context.Context, logRecordPointer string, unmask bool) (map[string]string, error)
	// GetLogGroupFields samples the 8 minutes either side of at, or the last
	// 15 minutes when at is zero.
	GetLogGroupFields(ctx context.Context, logGroup string, at time.Time) ([]LogGroupField, error)

	// TestMetricFilter runs a filter pattern over sample log messages.
	TestMetricFilter(ctx context.Context, filterPattern string, logEventMessages []string) ([]MetricFilterMatch, error)

	// Export tasks write a log group's events to an S3 bucket. A task moves
	// PENDING -> RUNNING -> COMPLETED, and the account runs one active task
	// at a time. DescribeExportTasks lists the newest task first.
	CreateExportTask(ctx context.Context, input *CreateExportTaskInput) (string, error)
	DescribeExportTasks(ctx context.Context, input DescribeExportTasksInput) ([]ExportTask, error)
	CancelExportTask(ctx context.Context, taskID string) error

	// GetAWSLogEvents and FilterAWSLogEvents are GetLogEvents and
	// FilterLogEvents with the unmask flag: data protection masks events at
	// ingest, and only an unmask read returns the original text.
	GetAWSLogEvents(ctx context.Context, input *LogQueryInput, unmask bool) ([]LogEvent, error)
	FilterAWSLogEvents(ctx context.Context, input *FilterLogEventsInput, unmask bool) ([]FilteredLogEvent, error)

	// Data protection policies take a log group name or ARN. Masking applies
	// to events ingested after the policy is put.
	PutDataProtectionPolicy(ctx context.Context, logGroupIdentifier, document string) (*DataProtectionPolicy, error)
	GetDataProtectionPolicy(ctx context.Context, logGroupIdentifier string) (*DataProtectionPolicy, error)
	DeleteDataProtectionPolicy(ctx context.Context, logGroupIdentifier string) error

	// Account policies apply to every log group in the account, or to the
	// groups the selection criteria pick.
	PutAccountPolicy(ctx context.Context, input *PutAccountPolicyInput) (*AccountPolicy, error)
	DescribeAccountPolicies(ctx context.Context, input DescribeAccountPoliciesInput) ([]AccountPolicy, error)
	DeleteAccountPolicy(ctx context.Context, policyName, policyType string) error

	// StartLiveTail opens a Live Tail session over events ingested from now
	// on. The session runs until ctx ends, Close is called, or it times out.
	StartLiveTail(ctx context.Context, input *StartLiveTailInput) (LiveTailSession, error)
}

// LogGroupTagger is an OPTIONAL capability, discovered by type assertion: AWS
// CloudWatch Logs keeps the tags of a log group.
type LogGroupTagger interface {
	TagLogGroup(ctx context.Context, name string, tags map[string]string) error
	UntagLogGroup(ctx context.Context, name string, keys []string) error
	ListLogGroupTags(ctx context.Context, name string) (map[string]string, error)
}
