// Package driver defines the BigQuery metadata control-plane interface and
// its resource types. It covers the dataset and table surface real
// google.golang.org/api/bigquery/v2 clients, gcloud, and the Terraform
// google_bigquery_dataset / google_bigquery_table resources drive.
//
// Types here are semantic (time.Time, int64, recursive Field trees); the GCP
// wire handler (server/gcp/bigquery) owns the wire representation: the
// epoch-millis-string timestamps, the quoted-int64 counters, and the
// "{project}:{dataset}[.{table}]" id format BigQuery emits.
//
// Scope is the metadata control plane only: dataset + table CRUD, list, and
// full schema round-trip. Query job execution, streaming inserts, and the
// other data-plane surfaces are out of scope (see the buildout backlog).
package driver

import (
	"context"
	"time"
)

// Views of a dataset, the part of it GetDatasetView returns. An unspecified view
// is DatasetViewBasic: the metadata and the access list. DatasetViewBasicReplica
// and DatasetViewFull add replication details, which a Dataset does not model, so
// they return the same fields.
const (
	DatasetViewUnspecified  = "DATASET_VIEW_UNSPECIFIED"
	DatasetViewMetadata     = "METADATA"
	DatasetViewACL          = "ACL"
	DatasetViewBasic        = "BASIC"
	DatasetViewBasicReplica = "BASIC_REPLICA_METADATA_VIEW"
	DatasetViewFull         = "FULL"
)

// Views of a table, the part of it GetTableView returns. An unspecified view is
// TableViewStorageStats, and TableViewFull returns the same fields.
const (
	TableViewUnspecified  = "TABLE_METADATA_VIEW_UNSPECIFIED"
	TableViewBasic        = "BASIC"
	TableViewStorageStats = "STORAGE_STATS"
	TableViewFull         = "FULL"
)

// ReasonDatasetInUse is a FailedPrecondition for a delete of a dataset that still
// holds tables.
// https://cloud.google.com/bigquery/docs/error-messages
const ReasonDatasetInUse = "resourceInUse"

// ReasonConditionNotMet is a FailedPrecondition for a patch or update whose etag
// is not the current one.
const ReasonConditionNotMet = "conditionNotMet"

// BigQuery is the metadata control plane for datasets and tables.
//
//cloudemu:primary
type BigQuery interface {
	// InsertDataset creates a dataset under project. It returns AlreadyExists
	// when the datasetId is already taken.
	InsertDataset(ctx context.Context, project string, ds *Dataset) (*Dataset, error)
	// GetDataset returns the dataset, or NotFound.
	GetDataset(ctx context.Context, project, datasetID string) (*Dataset, error)
	// GetDatasetView is GetDataset limited to a view: DatasetViewMetadata leaves
	// out the access list, DatasetViewACL leaves out everything but the access
	// list, the etag, and the reference. An unknown view is InvalidArgument.
	GetDatasetView(ctx context.Context, project, datasetID, view string) (*Dataset, error)
	// ListDatasets returns every dataset in project, ordered by datasetId.
	ListDatasets(ctx context.Context, project string) ([]*Dataset, error)
	// ListDatasetsPage returns one page of the datasets that opts selects, ordered
	// by datasetId. Unlike ListDatasets it leaves out hidden datasets, whose ID
	// starts with an underscore, unless opts.All is set. An invalid filter or page
	// token is InvalidArgument.
	ListDatasetsPage(ctx context.Context, project string, opts DatasetListOptions) (*DatasetPage, error)
	// PatchDataset merges the supplied fields of patch into the dataset (the
	// datasets.patch / HTTP PATCH semantics: labels are merged, other supplied
	// fields overwrite). It returns NotFound when the dataset is absent.
	PatchDataset(ctx context.Context, project, datasetID string, patch *DatasetPatch) (*Dataset, error)
	// UpdateDataset replaces the dataset's mutable fields with the supplied
	// patch (the datasets.update / HTTP PUT semantics: an omitted field is
	// cleared, except the location and the access list, which are kept).
	UpdateDataset(ctx context.Context, project, datasetID string, ds *DatasetPatch) (*Dataset, error)
	// DeleteDataset removes the dataset. When deleteContents is false and the
	// dataset still holds tables, it returns ReasonDatasetInUse.
	DeleteDataset(ctx context.Context, project, datasetID string, deleteContents bool) error

	// InsertTable creates a table under project/datasetID. It returns
	// AlreadyExists when the tableId is taken, NotFound when the dataset is
	// absent.
	InsertTable(ctx context.Context, project, datasetID string, tbl *Table) (*Table, error)
	// GetTable returns the table, or NotFound.
	GetTable(ctx context.Context, project, datasetID, tableID string) (*Table, error)
	// GetTableView is GetTable limited to a view: TableViewBasic leaves out the
	// storage statistics (NumRows, NumBytes, and LastModifiedTime). An unknown
	// view is InvalidArgument.
	GetTableView(ctx context.Context, project, datasetID, tableID, view string) (*Table, error)
	// ListTables returns every table in the dataset, ordered by tableId.
	ListTables(ctx context.Context, project, datasetID string) ([]*Table, error)
	// ListTablesPage returns one page of the dataset's tables, ordered by tableId.
	// An invalid page token is InvalidArgument.
	ListTablesPage(ctx context.Context, project, datasetID string, opts PageOptions) (*TablePage, error)
	// PatchTable merges the supplied fields of patch into the table (labels are
	// merged; a supplied schema/other field overwrites). NotFound when absent.
	PatchTable(ctx context.Context, project, datasetID, tableID string, patch *TablePatch) (*Table, error)
	// UpdateTable replaces the table's mutable fields with the supplied patch.
	UpdateTable(ctx context.Context, project, datasetID, tableID string, tbl *TablePatch) (*Table, error)
	// DeleteTable removes the table, or NotFound.
	DeleteTable(ctx context.Context, project, datasetID, tableID string) error
}

// PageOptions selects one page of a list.
type PageOptions struct {
	MaxResults uint32 // most items on the page; 0 means the default, 10000
	PageToken  string // NextPageToken of the page before; empty for the first page
}

// DatasetListOptions selects the datasets of a list, and one page of them.
type DatasetListOptions struct {
	PageOptions

	All bool // also list hidden datasets
	// Filter keeps the datasets with the given labels: up to 10 expressions of the
	// form labels.key[:value], separated by spaces. Empty keeps every dataset.
	Filter string
}

// DatasetPage is one page of datasets.
type DatasetPage struct {
	Datasets      []*Dataset
	NextPageToken string // empty on the last page
}

// TablePage is one page of a dataset's tables.
type TablePage struct {
	Tables        []*Table
	NextPageToken string // empty on the last page
	TotalItems    int    // number of tables in the dataset
}

// Dataset is BigQuery dataset metadata.
type Dataset struct {
	ProjectID string
	DatasetID string

	FriendlyName string
	Description  string
	// DefaultTableExpirationMs is the default table lifetime in milliseconds;
	// 0 means unset (BigQuery has no valid 0 expiration). A table inserted
	// without an ExpirationTime expires that long after its creation, unless
	// it is time-partitioned and DefaultPartitionExpirationMs is set.
	DefaultTableExpirationMs int64
	// DefaultPartitionExpirationMs is the default partition expiration in
	// milliseconds for newly created time-partitioned tables; 0 means unset.
	// When set, it overrides DefaultTableExpirationMs for partitioned tables.
	DefaultPartitionExpirationMs int64
	Location                     string
	Labels                       map[string]string
	Access                       []AccessEntry

	Etag             string
	CreationTime     time.Time
	LastModifiedTime time.Time
}

// DatasetPatch carries the mutable dataset fields a patch/update request
// supplies. A nil pointer field was omitted by the caller; patch leaves an
// omitted field unchanged, update clears it.
type DatasetPatch struct {
	// Reference, when set, must name the dataset being changed.
	Reference *DatasetReference

	FriendlyName                 *string
	Description                  *string
	DefaultTableExpirationMs     *int64
	DefaultPartitionExpirationMs *int64
	Location                     *string // immutable: a value other than the dataset's location is InvalidArgument
	Labels                       map[string]string
	LabelsSet                    bool     // true when the request supplied labels; with nil Labels and LabelsRemoved it removes them all
	LabelsRemoved                []string // label keys a patch deletes (sent with a null value)
	Access                       []AccessEntry
	AccessSet                    bool // true when the request supplied an access array
	// Etag, when neither empty nor "*", must be the dataset's current etag;
	// otherwise the request fails with ReasonConditionNotMet.
	Etag string
	// IfMatch, when non-empty, takes precedence over Etag: one of its etags must
	// be the current one, or it must be the single wildcard entry "*".
	IfMatch []string
}

// AccessEntry is one dataset access-control grant. Only one of the target
// fields is set per entry; unset fields round-trip as absent.
type AccessEntry struct {
	Role         string
	UserByEmail  string
	GroupByEmail string
	SpecialGroup string
	Domain       string
	IamMember    string
	View         *TableReference
	Routine      *RoutineReference
	Dataset      *DatasetAccessEntry
}

// DatasetAccessEntry grants access to all tables of another dataset.
type DatasetAccessEntry struct {
	Dataset     *DatasetReference
	TargetTypes []string
}

// DatasetReference identifies a dataset.
type DatasetReference struct {
	ProjectID string
	DatasetID string
}

// RoutineReference identifies a routine granted dataset access.
type RoutineReference struct {
	ProjectID string
	DatasetID string
	RoutineID string
}

// Table is BigQuery table (or view) metadata.
type Table struct {
	ProjectID string
	DatasetID string
	TableID   string

	FriendlyName string
	Description  string
	Type         string // TABLE or VIEW; defaults to TABLE
	Schema       []Field
	Labels       map[string]string

	TimePartitioning *TimePartitioning
	Clustering       []string
	View             *ViewDefinition

	NumRows  int64
	NumBytes int64

	Etag             string
	CreationTime     time.Time
	LastModifiedTime time.Time
	// ExpirationTime is the table's absolute expiry; zero means no expiry.
	ExpirationTime time.Time
}

// TablePatch carries the mutable table fields a patch/update supplies.
type TablePatch struct {
	// Reference, when set, must name the table being changed.
	Reference *TableReference

	FriendlyName     *string
	Description      *string
	Schema           []Field
	SchemaSet        bool // true when the request supplied a schema (even empty)
	Labels           map[string]string
	LabelsSet        bool     // as DatasetPatch.LabelsSet
	LabelsRemoved    []string // as DatasetPatch.LabelsRemoved
	TimePartitioning *TimePartitioning
	// TimePartitioningSet, with a nil TimePartitioning, clears the partitioning.
	TimePartitioningSet bool
	// On PATCH, nonzero partition settings are always supplied. These flags
	// distinguish explicit empty settings from omitted ones.
	PartitionTypeSet       bool
	PartitionFieldSet      bool
	PartitionExpirationSet bool
	Clustering             []string
	ClusteringSet          bool
	View                   *ViewDefinition // a patch keeps the query or dialect it omits
	ViewSet                bool            // with a nil View, clears the view
	ExpirationTime         *time.Time
	Etag                   string   // as DatasetPatch.Etag
	IfMatch                []string // as DatasetPatch.IfMatch
}

// TableReference identifies a table.
type TableReference struct {
	ProjectID string
	DatasetID string
	TableID   string
}

// Field is one schema column, recursive for RECORD/STRUCT nesting.
type Field struct {
	Name        string
	Type        string
	Mode        string // NULLABLE (default), REQUIRED, or REPEATED
	Description string
	Fields      []Field // nested fields for a RECORD/STRUCT column
}

// TimePartitioning is a table's time-based partitioning spec.
type TimePartitioning struct {
	Type         string
	Field        string
	ExpirationMs int64
}

// ViewDefinition is a logical view's SQL. It round-trips as metadata; the
// query is never executed by the control plane.
type ViewDefinition struct {
	Query string
	// UseLegacySQL selects the SQL dialect.
	UseLegacySQL bool
	// UseLegacySQLOmitted is true when the request left out UseLegacySQL, which is
	// then ignored: an insert or update takes the default, true, and a patch keeps
	// the current value. It is false in a returned view.
	UseLegacySQLOmitted bool
}
