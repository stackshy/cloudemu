package driver

import (
	"context"
	"encoding/json"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Results of a document write.
const (
	ResultCreated  = "created"
	ResultUpdated  = "updated"
	ResultDeleted  = "deleted"
	ResultNotFound = "not_found"
	ResultNoop     = "noop"
)

// Health statuses of a cluster.
const (
	HealthGreen  = "green"
	HealthYellow = "yellow"
	HealthRed    = "red"
)

// DomainEndpoint is what a data-plane request addresses: a region with the host
// of a domain endpoint, or with the name of a domain.
type DomainEndpoint struct {
	Region string
	Host   string
	Name   string
}

// IndexSelector names indexes: a list with commas and "*" wildcards, or all of
// them when Names is empty.
type IndexSelector struct {
	Names string
	// IgnoreUnavailable skips a named index that does not exist.
	IgnoreUnavailable bool
	// ForbidNoIndices fails a wildcard that matches no index
	// (allow_no_indices=false).
	ForbidNoIndices bool
}

// ClusterHealthInput selects what GetClusterHealth reports.
type ClusterHealthInput struct {
	// IndexSelector limits the report to these indexes. A named one that does
	// not exist makes the status red, and the call times out waiting for it.
	IndexSelector
	// WaitForStatus is the worst status the caller accepts, or empty. Nothing
	// changes the health while a call runs, so a worse one times out at once.
	WaitForStatus string
}

// ClusterHealth is the shard allocation of a cluster.
type ClusterHealth struct {
	ClusterName         string  `json:"cluster_name"`
	Status              string  `json:"status"`
	TimedOut            bool    `json:"timed_out"`
	Nodes               int     `json:"number_of_nodes"`
	DataNodes           int     `json:"number_of_data_nodes"`
	DiscoveredMaster    *bool   `json:"discovered_master,omitempty"`
	DiscoveredManager   *bool   `json:"discovered_cluster_manager,omitempty"`
	ActivePrimaryShards int     `json:"active_primary_shards"`
	ActiveShards        int     `json:"active_shards"`
	RelocatingShards    int     `json:"relocating_shards"`
	InitializingShards  int     `json:"initializing_shards"`
	UnassignedShards    int     `json:"unassigned_shards"`
	DelayedUnassigned   int     `json:"delayed_unassigned_shards"`
	PendingTasks        int     `json:"number_of_pending_tasks"`
	InFlightFetch       int     `json:"number_of_in_flight_fetch"`
	TaskMaxWaitMillis   int     `json:"task_max_waiting_in_queue_millis"`
	ActiveShardsPercent float64 `json:"active_shards_percent_as_number"`
}

// IndexStats is the size and the health of one index.
type IndexStats struct {
	Health, Index, UUID string
	Shards, Replicas    int
	Documents           int
	// StoreBytes is the size of the stored document sources over all assigned
	// copies, and PrimaryBytes over the primaries.
	StoreBytes, PrimaryBytes int64
}

// DescribeIndexesInput selects indexes and what to return of them.
type DescribeIndexesInput struct {
	IndexSelector
	Settings, Mappings, Aliases bool
}

// WriteDocumentInput is a write of one document.
type WriteDocumentInput struct {
	// Index is created when it is missing.
	Index string
	// ID is generated when it is empty.
	ID string
	// Body is the document, or for UpdateDocument the update request.
	Body []byte
	// Create fails the write when the document exists.
	Create bool
	// IfSeqNo and IfPrimaryTerm make the write conditional on the stored
	// document; they are set together.
	IfSeqNo, IfPrimaryTerm *int64
}

// DeleteDocumentInput is a delete of one document. The conditions are as in
// WriteDocumentInput.
type DeleteDocumentInput struct {
	Index, ID              string
	Create                 bool
	IfSeqNo, IfPrimaryTerm *int64
}

// ShardResult is the "_shards" object of a write.
type ShardResult struct {
	Total      int `json:"total"`
	Successful int `json:"successful"`
	Failed     int `json:"failed"`
}

// WriteResult is the answer to a document write. Result says what happened.
type WriteResult struct {
	Index       string      `json:"_index"`
	Type        string      `json:"_type,omitempty"`
	ID          string      `json:"_id"`
	Version     int64       `json:"_version"`
	Result      string      `json:"result"`
	Shards      ShardResult `json:"_shards"`
	SeqNo       int64       `json:"_seq_no"`
	PrimaryTerm int64       `json:"_primary_term"`
}

// SourceFilter selects the parts of a document source to return. The zero
// value returns all of it.
type SourceFilter struct {
	Disabled           bool
	Includes, Excludes []string
}

// GetDocumentInput names a document and the parts of its source to return.
type GetDocumentInput struct {
	Index, ID string
	Source    SourceFilter
}

// GetResult is a stored document.
type GetResult struct {
	Index       string          `json:"_index"`
	Type        string          `json:"_type,omitempty"`
	ID          string          `json:"_id"`
	Version     *int64          `json:"_version,omitempty"`
	SeqNo       *int64          `json:"_seq_no,omitempty"`
	PrimaryTerm *int64          `json:"_primary_term,omitempty"`
	Found       bool            `json:"found"`
	Source      json.RawMessage `json:"_source,omitempty"`
}

// MultiGetInput asks for several documents.
type MultiGetInput struct {
	// Index is the index of a document that names none.
	Index string
	// Body is {"docs": [{"_index", "_id", "_source"}]} or {"ids": [...]}.
	Body []byte
	// Source applies to a document that has no filter of its own.
	Source SourceFilter
}

// MultiGetItem is the answer for one document of a multi-get: its Result, or
// the Err that kept it from being read.
type MultiGetItem struct {
	Index, ID string
	Result    *GetResult
	Err       error
}

// BulkItem is the answer to one action of a bulk request: its Result, or the
// Err it failed with. A failed action does not stop the others.
type BulkItem struct {
	// Op is index, create, update or delete.
	Op              string
	Index, Type, ID string
	Result          *WriteResult
	Err             error
}

// SearchResult is the answer to a search.
type SearchResult struct {
	Took     int          `json:"took"`
	TimedOut bool         `json:"timed_out"`
	Shards   SearchShards `json:"_shards"`
	Hits     Hits         `json:"hits"`
}

// SearchInput is a search over the indexes of the selector.
type SearchInput struct {
	IndexSelector
	// Body is the JSON body of the REST API.
	Body []byte
	// RequireAllShards fails a search that fails on some of the shards
	// (allow_partial_search_results=false). Without it the answer has the hits
	// of the others.
	RequireAllShards bool
}

// DeleteByQueryInput deletes the documents that match the query in Body.
type DeleteByQueryInput struct {
	IndexSelector
	Body []byte
	// ScrollSize is how many documents one batch has, or nil for the default.
	ScrollSize *int
}

// SearchShards is the "_shards" object of a search.
type SearchShards struct {
	Total      int `json:"total"`
	Successful int `json:"successful"`
	Skipped    int `json:"skipped"`
	Failed     int `json:"failed"`
	// Failures has one entry for each index whose shards failed.
	Failures []ShardFailure `json:"failures,omitempty"`
}

// ShardFailure is why the shards of one index failed.
type ShardFailure struct {
	Shard  int            `json:"shard"`
	Index  string         `json:"index"`
	Reason map[string]any `json:"reason"`
}

// Hits is the page of matching documents.
type Hits struct {
	Total    *Total       `json:"total,omitempty"`
	MaxScore *json.Number `json:"max_score"`
	Hits     []Hit        `json:"hits"`
}

// Total is the number of matches; Relation is "gte" when counting stopped.
type Total struct {
	Value    int    `json:"value"`
	Relation string `json:"relation"`
}

// Hit is one matching document.
type Hit struct {
	Index       string          `json:"_index"`
	Type        string          `json:"_type,omitempty"`
	ID          string          `json:"_id"`
	Version     *int64          `json:"_version,omitempty"`
	SeqNo       *int64          `json:"_seq_no,omitempty"`
	PrimaryTerm *int64          `json:"_primary_term,omitempty"`
	Score       *json.Number    `json:"_score"`
	Source      json.RawMessage `json:"_source,omitempty"`
	Sort        []any           `json:"sort,omitempty"`
}

// CountResult is the number of documents that match a query.
type CountResult struct {
	Shards SearchShards `json:"_shards"`
	Count  int          `json:"count"`
}

// DeleteByQueryResult is the answer to a delete by query.
type DeleteByQueryResult struct {
	Took             int            `json:"took"`
	TimedOut         bool           `json:"timed_out"`
	Total            int            `json:"total"`
	Deleted          int            `json:"deleted"`
	Batches          int            `json:"batches"`
	VersionConflicts int            `json:"version_conflicts"`
	Noops            int            `json:"noops"`
	Retries          map[string]int `json:"retries"`
	ThrottledMillis  int            `json:"throttled_millis"`
	RequestsPerSec   float64        `json:"requests_per_second"`
	ThrottledUntil   int            `json:"throttled_until_millis"`
	Failures         []any          `json:"failures"`
}

// DataPlane is the REST API the cluster of a domain serves at its own
// endpoint. OpenSearch embeds it.
//
// Every operation looks its domain up, so it fails with
// ResourceNotFoundException once the domain is deleted, and with
// DependencyFailureException while the cluster does not serve requests. An
// error the cluster itself answers with has a SearchFailure as its details. An
// operation that reaches the cluster is one request in the AWS/ES metrics.
type DataPlane interface {
	// FindDomain returns the name of the domain a request addresses. It is the
	// routing step before an operation, not a request.
	FindDomain(ctx context.Context, ep DomainEndpoint) (string, error)
	// RefuseRequest takes a request the cluster refuses before it runs an
	// operation, such as one for an API it does not have. It counts the request
	// and returns refusal, or the error of a domain that serves no requests.
	RefuseRequest(ctx context.Context, domainName string, refusal error) error

	// Cluster.
	GetClusterInfo(ctx context.Context, domainName string) (map[string]any, error)
	GetClusterHealth(ctx context.Context, domainName string, in ClusterHealthInput) (*ClusterHealth, error)
	ListIndexStats(ctx context.Context, domainName string, sel IndexSelector) ([]IndexStats, error)

	// Indexes. A body is the JSON body of the REST API.
	PutIndex(ctx context.Context, domainName, indexName string, body []byte) error
	DescribeIndexes(ctx context.Context, domainName string, in DescribeIndexesInput) (map[string]any, error)
	IndexesExist(ctx context.Context, domainName, indexes string) (bool, error)
	DeleteIndexes(ctx context.Context, domainName string, sel IndexSelector) error
	PutIndexMapping(ctx context.Context, domainName string, sel IndexSelector, body []byte) error
	PutIndexSettings(ctx context.Context, domainName string, sel IndexSelector, body []byte) error
	RefreshIndexes(ctx context.Context, domainName string, sel IndexSelector) (*ShardResult, error)

	// Documents. GetDocument reports a missing document with Found false, and
	// GetDocumentSource with an error.
	IndexDocument(ctx context.Context, domainName string, in *WriteDocumentInput) (*WriteResult, error)
	UpdateDocument(ctx context.Context, domainName string, in *WriteDocumentInput) (*WriteResult, error)
	DeleteDocument(ctx context.Context, domainName string, in DeleteDocumentInput) (*WriteResult, error)
	GetDocument(ctx context.Context, domainName string, in *GetDocumentInput) (*GetResult, error)
	GetDocumentSource(ctx context.Context, domainName string, in *GetDocumentInput) (json.RawMessage, error)
	MultiGetDocuments(ctx context.Context, domainName string, in *MultiGetInput) ([]MultiGetItem, error)
	BulkDocuments(ctx context.Context, domainName, defaultIndex string, body []byte) ([]BulkItem, error)

	// Search. A body is the JSON body of the REST API.
	SearchDocuments(ctx context.Context, domainName string, in SearchInput) (*SearchResult, error)
	CountDocuments(ctx context.Context, domainName string, sel IndexSelector, body []byte) (*CountResult, error)
	DeleteDocumentsByQuery(ctx context.Context, domainName string, in DeleteByQueryInput) (*DeleteByQueryResult, error)
}

// ParseInt reads a parameter that is a 32-bit number.
func ParseInt(name, s string) (int, error) {
	n, err := strconv.ParseInt(s, 10, 32)
	if err != nil {
		return 0, NewSearchError(cerrors.InvalidArgument, TypeIllegalArgument,
			"Failed to parse int parameter ["+name+"] with value ["+s+"]", SearchFailure{})
	}

	return int(n), nil
}

// ParseSeqNo reads an if_seq_no or if_primary_term value.
func ParseSeqNo(name, s string) (*int64, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return nil, NewSearchError(cerrors.InvalidArgument, TypeIllegalArgument,
			"Failed to parse long parameter ["+name+"] with value ["+s+"]", SearchFailure{})
	}

	return &n, nil
}
