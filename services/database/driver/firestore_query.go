package driver

import "time"

// FirestoreFilterKind is what a FirestoreFilter tests.
type FirestoreFilterKind int

// Filter kinds. The zero value matches every document.
const (
	FirestoreMatchAll  FirestoreFilterKind = iota
	FirestoreCompare                       // Path against Value
	FirestoreUnary                         // Path alone
	FirestoreComposite                     // Filters together
)

// FirestoreFilter is one node of a where clause. Op is the operator as the API
// names it, such as "EQUAL", "IS_NULL" or "AND".
type FirestoreFilter struct {
	Kind    FirestoreFilterKind
	Op      string
	Path    string
	Value   any
	Filters []FirestoreFilter
}

// FirestoreOrder is one field of an order by clause.
type FirestoreOrder struct {
	Path       string
	Descending bool
}

// FirestoreCursor is a position in the ordered result: a value for each of the
// first fields of the order. Before puts it just before the documents there.
type FirestoreCursor struct {
	Values []any
	Before bool
}

// FirestoreCollectionSelector picks the collection to query below the parent,
// or with AllDescendants every collection of that id at any depth.
type FirestoreCollectionSelector struct {
	CollectionID   string
	AllDescendants bool
}

// FirestoreQuery is a structured query. Parent is the path of the document it
// runs below, "" for the root of the database. A nil Select returns whole
// documents. Transaction and NewTransaction work as in FirestoreRead for
// RunQuery and RunAggregationQuery; PartitionQuery does not use them.
type FirestoreQuery struct {
	Project        string
	Database       string
	Parent         string
	From           []FirestoreCollectionSelector
	Where          *FirestoreFilter
	OrderBy        []FirestoreOrder
	StartAt        *FirestoreCursor
	EndAt          *FirestoreCursor
	Offset         int
	Limit          int
	Select         []string
	Transaction    string
	NewTransaction *FirestoreTransactionOptions
}

// FirestoreFound is a document a query returned.
type FirestoreFound struct {
	FirestoreDocument
	Item map[string]any
}

// FirestoreQueryResult is what a query returned, in order. Transaction is the
// token of the transaction the query opened, or "".
type FirestoreQueryResult struct {
	Documents   []FirestoreFound
	ReadTime    time.Time
	Transaction string
}

// FirestoreAggregationKind is what an aggregation computes.
type FirestoreAggregationKind int

// Aggregation kinds. The zero value is refused.
const (
	FirestoreCount FirestoreAggregationKind = iota + 1
	FirestoreSum
	FirestoreAvg
)

// FirestoreAggregation computes one value over the documents of a query. Path
// is the field of a sum or an average, UpTo the optional end of a count.
type FirestoreAggregation struct {
	Kind FirestoreAggregationKind
	Path string
	UpTo *int64
}

// FirestoreAggregationResult holds one value per aggregation. Transaction is
// the token of the transaction the query opened, or "".
type FirestoreAggregationResult struct {
	Values      []any
	ReadTime    time.Time
	Transaction string
}

// FirestoreList asks for documents of one collection in the order of OrderBy,
// then by id. After is the Next of the previous page.
type FirestoreList struct {
	Project    string
	Database   string
	Collection string
	OrderBy    []FirestoreOrder
	After      []any
	Limit      int
}

// FirestoreListResult is a page of documents. Next is the position of the last
// one, nil on the last page.
type FirestoreListResult struct {
	Items []map[string]any
	Next  []any
}
