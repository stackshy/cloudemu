package driver

import (
	"context"
	"encoding/json"
)

// FunctionDocuments is what GCPFunctions replaced. No backend implements it: it
// stays declared because a driver method goes only by an owner decision
// (TestGuardDriverMethodsOnlyGrow).
type FunctionDocuments interface {
	WriteFunctionDocument(ctx context.Context, w FunctionDocumentWrite) error
	DeleteFunctionDocument(ctx context.Context, del FunctionDocumentDelete) error
	Document(key string) (json.RawMessage, bool)
	DocumentKeys(prefix string) []string
}

// FunctionDocumentWrite is the input of FunctionDocuments.WriteFunctionDocument.
type FunctionDocumentWrite struct {
	Generation FunctionGeneration
	Name       string
	Verb       string
	Document   json.RawMessage
	Stages     []string
}

// FunctionDocumentDelete is the input of FunctionDocuments.DeleteFunctionDocument.
type FunctionDocumentDelete struct {
	Generation FunctionGeneration
	Name       string
	Stages     []string
}
