package driver

import (
	"context"
	"time"
)

// FirestoreDocument names a document inside one database: the full path of its
// collection ("cities" or "cities/SF/landmarks") and its id.
type FirestoreDocument struct {
	Collection string
	ID         string
}

// FirestorePrecondition is what must hold for a document before it is written.
// A nil member is not checked.
type FirestorePrecondition struct {
	Exists     *bool
	UpdateTime *time.Time
}

// FirestoreTransformOp is the kind of a field transform.
type FirestoreTransformOp int

// Field transform kinds. The zero value is a kind the service does not know,
// which a write skips.
const (
	FirestoreServerTime FirestoreTransformOp = iota + 1
	FirestoreIncrement
	FirestoreMaximum
	FirestoreMinimum
	FirestoreAppendMissing
	FirestoreRemoveAll
)

// FirestoreTransform computes one field from its stored value. Operand is the
// number of an increment, maximum or minimum; Elements the values an array
// transform adds or removes.
type FirestoreTransform struct {
	Path     []string // field path, one entry per nested map
	Op       FirestoreTransformOp
	Operand  any
	Elements []any
}

// FirestoreWriteKind is what a write does to its document.
type FirestoreWriteKind int

// Write kinds.
const (
	FirestoreUpdate FirestoreWriteKind = iota
	FirestoreDelete
	FirestoreTransformOnly
)

// FirestoreWrite is one write of a commit. An update with a nil Mask replaces
// the document; with a Mask it changes the listed field paths, removing those
// Fields does not have, and keeps the rest.
//
// Name is the resource name the caller gave the document. It has to belong to
// the database written to, and names the document when Collection is empty.
type FirestoreWrite struct {
	FirestoreDocument
	Name         string
	Kind         FirestoreWriteKind
	Fields       map[string]any
	Mask         [][]string
	Transforms   []FirestoreTransform
	Precondition *FirestorePrecondition
}

// FirestoreCommit is a set of writes applied together. Transaction is the
// token of the transaction it ends, or "".
type FirestoreCommit struct {
	Project     string
	Database    string
	Transaction string
	Writes      []FirestoreWrite
}

// FirestoreWriteResult is the outcome of one write. Item is the stored
// document, nil after a delete. Err is set only by BatchWrite, whose writes
// fail one by one.
type FirestoreWriteResult struct {
	Item             map[string]any
	TransformResults []any
	Err              error
}

// FirestoreCommitResult is the outcome of a commit, one result per write.
// CommitTime is the update time of every document it wrote.
type FirestoreCommitResult struct {
	CommitTime time.Time
	Results    []FirestoreWriteResult
}

// FirestoreTransactionOptions says how a new transaction behaves. The zero
// value is a read-write transaction. A read-only one records nothing it reads,
// so writes of others never abort it, and its commit may not write.
type FirestoreTransactionOptions struct {
	ReadOnly bool
}

// FirestoreRead asks for documents, inside Transaction when it is set. With
// NewTransaction the read opens a transaction of its own; setting both is
// refused. Names are resource names, which have to belong to the database;
// without them the read is for Documents.
type FirestoreRead struct {
	Project        string
	Database       string
	Transaction    string
	NewTransaction *FirestoreTransactionOptions
	Documents      []FirestoreDocument
	Names          []string
}

// FirestoreReadResult holds one item per requested document, nil for a missing
// one. Transaction is the token of the transaction the read opened, or "".
type FirestoreReadResult struct {
	Documents   []FirestoreDocument
	Items       []map[string]any
	ReadTime    time.Time
	Transaction string
}

// FirestoreDocuments is an OPTIONAL capability, discovered by type assertion
// (like Backuper): the document writes and transactions of the Firestore API.
// Only the GCP Firestore mock implements it, so it stays off the cross-cloud
// Database interface.
type FirestoreDocuments interface {
	// BeginTransaction opens a transaction on a database and returns its token.
	BeginTransaction(ctx context.Context, project, database string) (string, error)
	// BeginReadOnlyTransaction opens a read-only transaction and returns its token.
	// Such a transaction records nothing it reads.
	BeginReadOnlyTransaction(ctx context.Context, project, database string) (string, error)
	// RollbackTransaction drops an open transaction. An unknown token is ignored.
	RollbackTransaction(ctx context.Context, transaction string) error
	// ReadDocuments reads documents at one point in time. Inside a transaction
	// it records what it read, for Commit to check.
	ReadDocuments(ctx context.Context, read FirestoreRead) (*FirestoreReadResult, error)
	// Commit applies every write or none. It fails with Aborted when a document
	// its transaction read has changed since; the transaction ends either way.
	Commit(ctx context.Context, commit FirestoreCommit) (*FirestoreCommitResult, error)
	// BatchWrite applies each write on its own and reports each outcome.
	BatchWrite(ctx context.Context, project, database string, writes []FirestoreWrite) (*FirestoreCommitResult, error)
	// ReadTime is the time of a read made now: never before a commit already
	// visible.
	ReadTime() time.Time
	// CheckDatabase fails with NotFound when a database was never created. The
	// calls above and below refuse such a database too.
	CheckDatabase(project, database string) error
	// RunQuery returns the documents a structured query matches.
	// Inside a transaction it records them, for Commit to check.
	RunQuery(ctx context.Context, query FirestoreQuery) (*FirestoreQueryResult, error)
	// RunAggregationQuery computes values over the documents a query matches.
	// Inside a transaction it records those documents, for Commit to check.
	RunAggregationQuery(ctx context.Context, query FirestoreQuery, aggregations []FirestoreAggregation) (*FirestoreAggregationResult, error)
	// PartitionQuery returns the resource names of up to count documents that
	// split a collection group query into ranges of similar size.
	PartitionQuery(ctx context.Context, query FirestoreQuery, count int) ([]string, error)
	// ListOrdered returns one page of a collection in a given order.
	ListOrdered(ctx context.Context, list FirestoreList) (*FirestoreListResult, error)
}

// FirestoreReasonNestedArray is the reason of the error for an array directly
// inside an array.
const FirestoreReasonNestedArray = "FirestoreNestedArray"
