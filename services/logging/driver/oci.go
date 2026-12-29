package driver

import "context"

import "time"

// OCILogGroup is an OCI log group.
type OCILogGroup struct {
	ID               string
	CompartmentID    string
	DisplayName      string
	Description      string
	LifecycleState   string
	TimeCreated      string
	TimeLastModified string
	FreeformTags     map[string]string
	// RetentionDays is the retention new logs in the group inherit. Real OCI
	// carries retention on the log; the portable driver carries it on the
	// group, so the group holds the default the two agree on.
	RetentionDays int
}

// OCILogSource names the OCI service and resource feeding a SERVICE log.
type OCILogSource struct {
	SourceType string
	Service    string
	Resource   string
	Category   string
	Parameters map[string]string
}

// OCILogConfiguration is a log's source and archiving configuration.
type OCILogConfiguration struct {
	CompartmentID    string
	Source           OCILogSource
	ArchivingEnabled bool
}

// OCILog is an OCI log inside a log group.
type OCILog struct {
	ID                string
	LogGroupID        string
	CompartmentID     string
	TenancyID         string
	DisplayName       string
	LogType           string
	IsEnabled         bool
	RetentionDuration int
	Configuration     *OCILogConfiguration
	LifecycleState    string
	TimeCreated       string
	TimeLastModified  string
	FreeformTags      map[string]string
}

// OCILogEntry is a single ingested log entry.
type OCILogEntry struct {
	ID           string
	LogID        string
	Time         time.Time
	IngestedTime time.Time
	Data         string
	Source       string
	Subject      string
	Type         string
}

// OCILogEntryItem is one entry of a PutLogs batch.
type OCILogEntryItem struct {
	ID   string
	Data string
	Time time.Time
}

// OCILogEntryBatch is one batch of a PutLogs request. Entries with no time of
// their own take DefaultLogEntryTime.
type OCILogEntryBatch struct {
	Entries             []OCILogEntryItem
	Source              string
	Type                string
	Subject             string
	DefaultLogEntryTime time.Time
}

// OCILogGroupSpec describes a log group to create.
type OCILogGroupSpec struct {
	CompartmentID string
	DisplayName   string
	Description   string
	FreeformTags  map[string]string
	RetentionDays int
}

// OCILogGroupUpdate carries the mutable fields of a log group. A nil pointer
// leaves the field untouched.
type OCILogGroupUpdate struct {
	DisplayName  *string
	Description  *string
	FreeformTags map[string]string
}

// OCILogSpec describes a log to create.
type OCILogSpec struct {
	DisplayName       string
	LogType           string
	IsEnabled         bool
	RetentionDuration int
	Configuration     *OCILogConfiguration
	FreeformTags      map[string]string
}

// OCILogUpdate carries the mutable fields of a log. A nil pointer leaves the
// field untouched.
type OCILogUpdate struct {
	DisplayName       *string
	IsEnabled         *bool
	RetentionDuration *int
	Configuration     *OCILogConfiguration
	FreeformTags      map[string]string
}

// OCILogFilter narrows a ListLogs call to what the query parameters name.
type OCILogFilter struct {
	DisplayName    string
	LogType        string
	SourceService  string
	SourceResource string
	LifecycleState string
}

// OCILogSearchRequest is a loggingsearch query over a time range.
type OCILogSearchRequest struct {
	Query     string
	TimeStart time.Time
	TimeEnd   time.Time
	Limit     int
	// Offset is how many matching entries to skip, the page cursor's position.
	Offset          int
	ReturnFieldInfo bool
}

// OCILogSearchEntry is one entry a search matched, with the log it came from.
type OCILogSearchEntry struct {
	OCILogEntry

	CompartmentID string
	LogGroupID    string
	LogName       string
}

// OCILogSearchField describes a field of the returned records.
type OCILogSearchField struct {
	Name string
	Type string
}

// OCILogSearchResult is what SearchLogs returns.
type OCILogSearchResult struct {
	Entries []OCILogSearchEntry
	Fields  []OCILogSearchField
	// NextOffset is where the next page starts, or 0 when this is the last.
	NextOffset int
}

// OCILogging is OCI Logging where the portable driver cannot express it: log groups
// and logs have OCIDs and compartments, ingestion takes batches, and search has
// its own query language.
type OCILogging interface {
	CreateGroup(ctx context.Context, spec OCILogGroupSpec) (*OCILogGroup, error)
	GetGroup(ctx context.Context, id string) (*OCILogGroup, error)
	ListGroups(ctx context.Context, compartmentID, displayName string) ([]OCILogGroup, error)
	UpdateGroup(ctx context.Context, id string, u OCILogGroupUpdate) (*OCILogGroup, error)
	DeleteGroup(ctx context.Context, id string) (*OCILogGroup, error)
	MoveGroup(ctx context.Context, id, compartmentID string) error
	CreateLog(ctx context.Context, groupID string, spec OCILogSpec) (*OCILog, error)
	GetLog(ctx context.Context, groupID, logID string) (*OCILog, error)
	ListLogs(ctx context.Context, groupID string, f OCILogFilter) ([]OCILog, error)
	UpdateLog(ctx context.Context, groupID, logID string, u OCILogUpdate) (*OCILog, error)
	DeleteLog(ctx context.Context, groupID, logID string) (*OCILog, error)
	MoveLog(ctx context.Context, groupID, logID, targetGroupID string) (*OCILog, error)
	PutLogs(ctx context.Context, logID string, batches []OCILogEntryBatch) error
	SearchLogs(ctx context.Context, req OCILogSearchRequest) (*OCILogSearchResult, error)
}
