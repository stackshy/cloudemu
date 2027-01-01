package driver

import (
	"context"
	"encoding/json"
)

// The reasons a Cosmos DB document write is refused for, beside a missing
// document and a conflict.
const (
	// CosmosPreconditionFailed is an If-Match etag that is not the document's
	// current one, or a patch condition that does not hold.
	CosmosPreconditionFailed = "PreconditionFailed"
	// CosmosDocumentTooLarge is a patch whose result exceeds the item size
	// limit.
	CosmosDocumentTooLarge = "RequestEntityTooLarge"
)

// CosmosMaxDocumentBytes is the maximum size of a document.
const CosmosMaxDocumentBytes = 2 << 20

// CosmosWriteMode says what a document write does when a document with the same
// partition key and id exists or does not.
type CosmosWriteMode int

const (
	// CosmosCreate fails when the document exists.
	CosmosCreate CosmosWriteMode = iota
	// CosmosUpsert creates or replaces the document.
	CosmosUpsert
	// CosmosReplace fails when the document does not exist.
	CosmosReplace
)

// CosmosPatchOperation is one operation of a partial document update. Path and
// From are JSON pointers.
type CosmosPatchOperation struct {
	Op    string          `json:"op"`
	Path  string          `json:"path"`
	From  string          `json:"from,omitempty"`
	Value json.RawMessage `json:"value,omitempty"`
}

// CosmosPatch is a partial document update. Condition is an optional predicate,
// "FROM c WHERE ...", the current document must satisfy.
type CosmosPatch struct {
	Condition  string                 `json:"condition,omitempty"`
	Operations []CosmosPatchOperation `json:"operations"`
}

// CosmosDocuments is the Azure Cosmos DB document surface. Each call checks and
// writes in one step, gives the stored document a new _etag and _ts, and
// enforces the unique keys of the container. An ifMatch that is not empty or
// "*" must be the current _etag.
type CosmosDocuments interface {
	// CheckDocumentSize refuses a document body of more than
	// CosmosMaxDocumentBytes.
	CheckDocumentSize(size int) error
	// CheckNewDocument refuses a document without an id, or whose partition key
	// is not the one the request names (nil when it names none).
	CheckNewDocument(container string, doc map[string]any, partitionKey *string) error
	// CheckReplacement refuses a document that would move to another partition.
	CheckReplacement(container string, doc map[string]any, partitionKey string) error
	// WriteDocument stores doc and returns it as stored. created reports that no
	// document with its partition key and id existed.
	WriteDocument(
		ctx context.Context, container string, doc map[string]any, mode CosmosWriteMode, ifMatch string,
	) (stored map[string]any, created bool, err error)
	// PatchDocument applies the operations in order, or none when one fails.
	PatchDocument(
		ctx context.Context, container string, key map[string]any, patch *CosmosPatch, ifMatch string,
	) (map[string]any, error)
	// DeleteDocument returns the document it deleted.
	DeleteDocument(ctx context.Context, container string, key map[string]any, ifMatch string) (map[string]any, error)
}
