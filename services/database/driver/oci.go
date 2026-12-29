package driver

import "context"

// OCITableLimits is OCI's throughput and storage allocation for a table.
type OCITableLimits struct {
	MaxReadUnits    int
	MaxWriteUnits   int
	MaxStorageInGBs int
	CapacityMode    string
}

// OCIColumn is one column of a table schema, as declared in the DDL.
type OCIColumn struct {
	Name         string
	Type         string
	IsNullable   bool
	DefaultValue string
	HasDefault   bool
}

// OCITTL is OCI's table-level row expiry in days, set by USING TTL in the DDL.
// OCI reports a table's TTL in days, so the DDL's HOURS unit is refused
// rather than rounded into a value the schema could not report back.
type OCITTL struct {
	Days int
}

// OCISchema is what the create-table DDL declares. ShardKey and PrimaryKey are
// the full OCI key lists; the portable projection takes the shard column as
// the partition key and the remaining primary key column as the sort key.
type OCISchema struct {
	Columns    []OCIColumn
	PrimaryKey []string
	ShardKey   []string
	TTL        OCITTL
}

// OCIIndexKey is one column an index is built on.
type OCIIndexKey struct {
	ColumnName string
}

// OCIIndex is a secondary index on a table.
type OCIIndex struct {
	Name           string
	Keys           []OCIIndexKey
	LifecycleState string
}

// OCITable is an OCI NoSQL table.
type OCITable struct {
	ID                string
	Name              string
	CompartmentID     string
	DDLStatement      string
	Schema            OCISchema
	Limits            OCITableLimits
	LifecycleState    string
	TimeCreated       string
	TimeUpdated       string
	IsAutoReclaimable bool
	FreeformTags      map[string]string
}

// OCITableSpec describes a table to create over the OCI surface. A non-empty
// Name must match the table the DDL names.
type OCITableSpec struct {
	Name              string
	CompartmentID     string
	DDLStatement      string
	Limits            OCITableLimits
	IsAutoReclaimable bool
	FreeformTags      map[string]string
}

// OCITableUpdate carries the mutable fields of UpdateTable. A nil field leaves
// the stored value alone.
type OCITableUpdate struct {
	DDLStatement      string
	Limits            *OCITableLimits
	IsAutoReclaimable *bool
	FreeformTags      map[string]string
}

// OCIIndexSpec describes an index to build.
type OCIIndexSpec struct {
	Name    string
	Table   string
	Columns []string
	// JSONKeys says that a key names a path inside a JSON column, which the
	// emulator refuses.
	JSONKeys bool
}

// OCITableFilter narrows and orders a table listing as ListTables of the OCI
// API does. An empty field takes the default: every table, timeCreated, DESC.
type OCITableFilter struct {
	CompartmentID  string
	Name           string
	LifecycleState string
	SortBy         string
	SortOrder      string
}

// OCITableFinder lists tables by a filter.
type OCITableFinder interface {
	// FindOCITables returns the tables filter selects, in its order. A state, key
	// or order OCI does not have is an InvalidArgument error.
	FindOCITables(ctx context.Context, filter OCITableFilter) ([]OCITable, error)
}

// OCIRow is a stored row plus the metadata OCI reports alongside its value.
type OCIRow struct {
	Value            map[string]any
	TimeOfExpiration string
	Version          string
}

// OCIWriteOptions are UpdateRow's per-write settings. Option is IF_ABSENT,
// IF_PRESENT or empty. TTLDays, when set, replaces the table's TTL for the
// row, zero meaning it never expires. ExactMatch refuses a column the table
// does not declare instead of dropping it.
type OCIWriteOptions struct {
	Option     string
	TTLDays    *int
	ExactMatch bool
}

// OCIPutRowResult is the outcome of an OCI row write. A write refused by its
// IF_ABSENT or IF_PRESENT option is not an error: Version is empty and the
// row in the way, if any, is reported as Existing.
type OCIPutRowResult struct {
	Version  string
	Existing *OCIRow
}

// OCINoSQL is OCI NoSQL where the portable driver cannot express it. A table name is
// unique within a compartment only, so every call takes the compartment next to
// the name or OCID.
type OCINoSQL interface {
	OCITableFinder
	CreateOCITable(ctx context.Context, spec OCITableSpec) (*OCITable, error)
	GetOCITable(ctx context.Context, compartmentID, nameOrID string) (*OCITable, error)
	UpdateOCITable(ctx context.Context, compartmentID, nameOrID string, upd OCITableUpdate) (*OCITable, error)
	DeleteOCITable(ctx context.Context, compartmentID, nameOrID string, ifExists bool) (*OCITable, error)
	ChangeOCITableCompartment(ctx context.Context, compartmentID, nameOrID, toCompartmentID string) (*OCITable, error)
	CreateOCIIndex(
		ctx context.Context, compartmentID, nameOrID string, spec OCIIndexSpec, ifNotExists bool,
	) (*OCIIndex, error)
	GetOCIIndex(ctx context.Context, compartmentID, nameOrID, indexName string) (*OCIIndex, error)
	ListOCIIndexes(ctx context.Context, compartmentID, nameOrID, indexName string) ([]OCIIndex, error)
	DeleteOCIIndex(ctx context.Context, compartmentID, nameOrID, indexName string, ifExists bool) error
	GetOCIRow(ctx context.Context, compartmentID, nameOrID string, key map[string]string) (*OCIRow, error)
	PutOCIRow(
		ctx context.Context, compartmentID, nameOrID string, value map[string]any, opts OCIWriteOptions,
	) (*OCIPutRowResult, error)
	DeleteOCIRow(ctx context.Context, compartmentID, nameOrID string, key map[string]string) (bool, error)
	QueryOCI(ctx context.Context, compartmentID, statement, token string, limit int) (rows []map[string]any, next string, err error)
}
