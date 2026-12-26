package driver

import (
	"context"
	"encoding/json"
)

// FunctionDocuments is an optional capability of a Cloud Functions backend. It
// keeps the API resources of functions that FunctionInfo has no fields for:
// 2nd gen functions, and the trigger and deploy metadata of 1st gen ones.
//
// Writing or deleting the document is the last step of a create, update or
// delete, so those two calls leave the operation of the whole deploy.
type FunctionDocuments interface {
	// WriteFunctionDocument stores the document of a function, replacing any
	// previous one.
	WriteFunctionDocument(ctx context.Context, w FunctionDocumentWrite) error
	// DeleteFunctionDocument removes the document of a function. A function
	// made through the Go library has none, which is not an error.
	DeleteFunctionDocument(ctx context.Context, del FunctionDocumentDelete) error
	// Document returns the document stored under key (DocumentKey).
	Document(key string) (json.RawMessage, bool)
	// DocumentKeys returns the keys that start with prefix, in order.
	DocumentKeys(prefix string) []string
}

// FunctionGeneration is the generation of a Cloud Function, which decides the
// API version it is managed through.
type FunctionGeneration string

// The generations of a Cloud Function.
const (
	FunctionGen1 FunctionGeneration = "gen1"
	FunctionGen2 FunctionGeneration = "gen2"
)

// DocumentKey is the key of the document of the function named name
// ("projects/{p}/locations/{l}/functions/{f}").
func (g FunctionGeneration) DocumentKey(name string) string { return string(g) + "/" + name }

// FunctionDocumentWrite stores the API document of a deployed function.
type FunctionDocumentWrite struct {
	Generation FunctionGeneration
	// Name is "projects/{p}/locations/{l}/functions/{f}".
	Name string
	// Verb is "create" or "update".
	Verb     string
	Document json.RawMessage
	// Stages are the deploy stages the operation of a 2nd gen function reports.
	Stages []string
}

// FunctionDocumentDelete removes the document of a deleted function.
type FunctionDocumentDelete struct {
	Generation FunctionGeneration
	Name       string
	Stages     []string
}

const (
	// FunctionOperationService is the Service of a Cloud Functions operation
	// record.
	FunctionOperationService = "cloudfunctions"

	// FunctionGen2OperationPrefix starts the id of every v2 operation. Cloud Run
	// polls its operations at the same path, so the prefix tells whose one is.
	FunctionGen2OperationPrefix = "cf2-"
)

// FunctionOperationDetail is the Detail of a Cloud Functions operation record.
type FunctionOperationDetail struct {
	Generation FunctionGeneration `json:"generation"`
	Stages     []string           `json:"stages,omitempty"`
}

// FunctionGen1Result is the Result of the operation of a 1st gen create or
// update. The Result of a 2nd gen one is its document.
type FunctionGen1Result struct {
	Info     FunctionInfo    `json:"info"`
	Document json.RawMessage `json:"document"`
}
