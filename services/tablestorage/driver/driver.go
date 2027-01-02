// Package driver defines the interface for Azure Table Storage-style
// key/value entity stores. Entities live inside named tables and are addressed
// by a (PartitionKey, RowKey) pair; each entity is a flat bag of named
// properties.
//
// The interface is intentionally small: it mirrors the operations the Azure
// Table data-plane REST API (aztables) exercises, nothing more.
package driver

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// UpdateMode selects how UpdateEntity combines the supplied properties with an
// existing entity.
type UpdateMode int

const (
	// UpdateModeMerge merges the supplied properties into the existing entity,
	// leaving unmentioned properties untouched.
	UpdateModeMerge UpdateMode = iota
	// UpdateModeReplace replaces the entity wholesale with the supplied
	// properties.
	UpdateModeReplace
)

// Entity is a single Table Storage row: a flat map of property name to value.
// PartitionKey and RowKey are stored as ordinary properties (keys
// "PartitionKey" and "RowKey") so callers get them back verbatim. On read, the
// backend also injects the system properties "Timestamp" (Edm.DateTime string)
// and "odata.etag" so responses match the real service.
type Entity map[string]any

// MatchAny is the wildcard If-Match value that matches any current ETag, making
// a conditional operation unconditional (mirrors HTTP If-Match: *).
const MatchAny = "*"

// QueryOptions filters a QueryEntities call.
type QueryOptions struct {
	// PartitionKey, when non-empty, restricts results to a single partition.
	PartitionKey string
	// Filter is an OData $filter expression. The full comparison/logical
	// grammar (eq/ne/gt/ge/lt/le joined by and/or/not with parentheses over
	// string, numeric, boolean, datetime and guid literals) is supported.
	Filter string
	// Top requests the page size (values outside 1–1000 use 1000).
	Top int
	// Select is a raw comma-separated $select property-name list restricting
	// which properties each returned entity carries. Empty means no
	// projection: every stored property is returned. Only the named
	// properties (and odata.etag) are returned otherwise, as in the real Table
	// service: PartitionKey, RowKey and Timestamp only when selected.
	Select string
	// NextPartitionKey/NextRowKey are the continuation position from a prior
	// page; results resume at or after this (PartitionKey, RowKey).
	NextPartitionKey string
	NextRowKey       string
	// Within, when set, limits the query to the keys it contains. An entity
	// outside it neither counts toward Top nor starts the next page.
	Within interface {
		Contains(partitionKey, rowKey string) bool
	}
}

// QueryResult is a single page of a QueryEntities call. NextPartitionKey and
// NextRowKey are set when more entities remain; both empty means the last page.
type QueryResult struct {
	Entities         []Entity
	NextPartitionKey string
	NextRowKey       string
}

// BatchOpType is the operation an entity-group-transaction sub-request performs.
type BatchOpType int

const (
	// BatchInsert inserts a new entity; fails if it already exists.
	BatchInsert BatchOpType = iota
	// BatchUpsertReplace inserts or fully replaces an entity (no If-Match).
	BatchUpsertReplace
	// BatchUpsertMerge inserts or merges an entity (no If-Match).
	BatchUpsertMerge
	// BatchUpdateReplace replaces an existing entity; honors If-Match.
	BatchUpdateReplace
	// BatchUpdateMerge merges into an existing entity; honors If-Match.
	BatchUpdateMerge
	// BatchDelete deletes an existing entity; honors If-Match.
	BatchDelete
)

// BatchOp is one sub-operation of an entity group transaction. All ops in a
// transaction share a table and a PartitionKey.
type BatchOp struct {
	Type         BatchOpType
	PartitionKey string
	RowKey       string
	Entity       Entity
	IfMatch      string
	// Table is the table the op names, in the form ApplyBatch takes it. Empty
	// means the table of the ApplyBatch call.
	Table string
}

// BatchResult is the per-op outcome of a successful ApplyBatch, carrying the
// resulting ETag (empty for delete).
type BatchResult struct {
	ETag string
}

// ErrTableNotFound is returned by TableStorage methods when the referenced
// table itself does not exist. It is still a cerrors.NotFound error (so
// cerrors.IsNotFound(err) keeps classifying it correctly), but wire handlers
// can errors.Is(err, ErrTableNotFound) to tell it apart from a missing entity
// inside an existing table (also cerrors.NotFound) and report the real Table
// Storage "TableNotFound" error code instead of the generic "EntityNotFound".
var ErrTableNotFound = cerrors.New(cerrors.NotFound, "the table specified does not exist")

// TableStorage is the interface a Table Storage backend implements.
//
//cloudemu:primary
type TableStorage interface {
	CreateTable(ctx context.Context, name string) error
	DeleteTable(ctx context.Context, name string) error
	ListTables(ctx context.Context) ([]string, error)
	// CheckTable returns ErrTableNotFound unless the table exists.
	CheckTable(ctx context.Context, name string) error
	// CheckTableACL refuses Get and Set Table ACL on a missing table.
	CheckTableACL(ctx context.Context, name string) error

	InsertEntity(ctx context.Context, table, partitionKey, rowKey string, entity Entity) (etag string, err error)
	GetEntity(ctx context.Context, table, partitionKey, rowKey string) (Entity, error)
	UpdateEntity(
		ctx context.Context, table, partitionKey, rowKey string, entity Entity, mode UpdateMode, ifMatch string,
	) (etag string, err error)
	DeleteEntity(ctx context.Context, table, partitionKey, rowKey, ifMatch string) error
	QueryEntities(ctx context.Context, table string, opts QueryOptions) (QueryResult, error)

	// ApplyBatch atomically applies an entity group transaction: either every
	// op succeeds or none is applied. On failure the error has a BatchFailure detail
	// naming the failed op's index.
	ApplyBatch(ctx context.Context, table string, ops []BatchOp) ([]BatchResult, error)
}

// Reasons ApplyBatch refuses a change set with as a whole, before any op runs.
const (
	ReasonBatchPartitions = "CommandsInBatchActOnDifferentPartitions"
	ReasonBatchDuplicate  = "InvalidDuplicateRow"
)

// BatchFailure is the detail of the error ApplyBatch returns: the zero-based
// index of the op that failed. The error itself is the op's own. The Table
// service echoes the index at the front of the error message and rolls the
// whole change set back.
type BatchFailure struct {
	Index int
}

// ProjectEntity applies an OData $select list to e: only the named
// properties, their "<name>@odata.type" annotations and odata.etag are kept.
// An empty list returns e unchanged. See
// https://learn.microsoft.com/en-us/rest/api/storageservices/querying-tables-and-entities.
func ProjectEntity(e Entity, selectRaw string) Entity {
	if strings.TrimSpace(selectRaw) == "" {
		return e
	}

	keep := map[string]bool{"odata.etag": true}

	for _, name := range strings.Split(selectRaw, ",") {
		if name = strings.TrimSpace(name); name != "" {
			keep[name] = true
			keep[name+"@odata.type"] = true
		}
	}

	out := make(Entity, len(keep))

	for k, v := range e {
		if keep[k] {
			out[k] = v
		}
	}

	return out
}
