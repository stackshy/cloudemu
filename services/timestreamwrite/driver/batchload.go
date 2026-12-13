package driver

import "time"

// Batch load task statuses. The emulator reaches CREATED, IN_PROGRESS,
// SUCCEEDED and FAILED; PROGRESS_STOPPED and PENDING_RESUME are valid filter
// values but no task enters them.
const (
	BatchLoadCreated         = "CREATED"
	BatchLoadInProgress      = "IN_PROGRESS"
	BatchLoadFailed          = "FAILED"
	BatchLoadSucceeded       = "SUCCEEDED"
	BatchLoadProgressStopped = "PROGRESS_STOPPED"
	BatchLoadPendingResume   = "PENDING_RESUME"
)

// BatchLoadDataFormatCSV is the only supported source format.
const BatchLoadDataFormatCSV = "CSV"

// CsvConfiguration describes how a source CSV is parsed.
type CsvConfiguration struct {
	ColumnSeparator string
	EscapeChar      string
	NullValue       string
	QuoteChar       string
	TrimWhiteSpace  *bool
}

// DataSourceConfiguration locates the source objects of a batch load task.
type DataSourceConfiguration struct {
	DataFormat      string
	BucketName      string
	ObjectKeyPrefix string
	Csv             *CsvConfiguration
}

// DimensionMapping maps a source column to a destination dimension.
type DimensionMapping struct {
	SourceColumn      string
	DestinationColumn string
}

// MultiMeasureAttributeMapping maps a source column to one attribute of a
// multi-measure record.
type MultiMeasureAttributeMapping struct {
	SourceColumn                    string
	TargetMultiMeasureAttributeName string
	MeasureValueType                string
}

// MultiMeasureMappings builds one MULTI measure record per source row.
type MultiMeasureMappings struct {
	TargetMultiMeasureName        string
	MultiMeasureAttributeMappings []MultiMeasureAttributeMapping
}

// MixedMeasureMapping maps rows to a scalar or MULTI measure keyed by the value
// of the measure name column.
type MixedMeasureMapping struct {
	MeasureName                   string
	SourceColumn                  string
	TargetMeasureName             string
	MeasureValueType              string
	MultiMeasureAttributeMappings []MultiMeasureAttributeMapping
}

// DataModel maps source CSV columns to the target table's schema.
type DataModel struct {
	TimeColumn           string
	TimeUnit             string
	DimensionMappings    []DimensionMapping
	MeasureNameColumn    string
	MultiMeasureMappings *MultiMeasureMappings
	MixedMeasureMappings []MixedMeasureMapping
}

// DataModelConfiguration is the inline data model or the S3 object holding it.
type DataModelConfiguration struct {
	DataModel      *DataModel
	ModelBucket    string
	ModelObjectKey string
}

// ReportConfiguration is the S3 destination of the error report.
type ReportConfiguration struct {
	BucketName       string
	ObjectKeyPrefix  string
	EncryptionOption string
	KmsKeyID         string
}

// BatchLoadProgressReport counts what a batch load task has processed.
type BatchLoadProgressReport struct {
	RecordsProcessed        int64
	RecordsIngested         int64
	ParseFailures           int64
	RecordIngestionFailures int64
	FileFailures            int64
	BytesMetered            int64
}

// CreateBatchLoadTaskInput is the input to CreateBatchLoadTask.
type CreateBatchLoadTaskInput struct {
	ClientToken            string
	TargetDatabaseName     string
	TargetTableName        string
	DataSource             DataSourceConfiguration
	DataModelConfiguration *DataModelConfiguration
	ReportConfiguration    ReportConfiguration
	RecordVersion          int64
}

// BatchLoadTask is the summary of a task as ListBatchLoadTasks returns it.
type BatchLoadTask struct {
	TaskID          string
	TaskStatus      string
	DatabaseName    string
	TableName       string
	CreationTime    time.Time
	LastUpdatedTime time.Time
	ResumableUntil  *time.Time
}

// BatchLoadTaskDescription is the full task as DescribeBatchLoadTask returns it.
type BatchLoadTaskDescription struct {
	TaskID                 string
	TaskStatus             string
	ErrorMessage           string
	TargetDatabaseName     string
	TargetTableName        string
	DataSource             DataSourceConfiguration
	DataModelConfiguration *DataModelConfiguration
	ReportConfiguration    ReportConfiguration
	RecordVersion          int64
	ProgressReport         BatchLoadProgressReport
	CreationTime           time.Time
	LastUpdatedTime        time.Time
	ResumableUntil         *time.Time
}
