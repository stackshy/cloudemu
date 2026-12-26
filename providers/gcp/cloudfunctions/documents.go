package cloudfunctions

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// Documents implements driver.FunctionDocuments, so the documents are
// snapshotted with the functions they describe.
type Documents struct {
	docs *memstore.Store[json.RawMessage]
}

// NewDocuments returns an empty document store.
func NewDocuments() *Documents {
	return &Documents{docs: memstore.New[json.RawMessage]()}
}

// WriteFunctionDocument stores the document of a function, replacing any
// previous one.
//
//nolint:gocritic // hugeParam: the write is a value like every other driver input.
func (d *Documents) WriteFunctionDocument(_ context.Context, w driver.FunctionDocumentWrite) error {
	d.docs.Set(w.Generation.DocumentKey(w.Name), slices.Clone(w.Document))

	return nil
}

// DeleteFunctionDocument removes the document of a function. A function made
// through the Go library has none, which is not an error.
func (d *Documents) DeleteFunctionDocument(_ context.Context, del driver.FunctionDocumentDelete) error {
	d.docs.Delete(del.Generation.DocumentKey(del.Name))

	return nil
}

// Document returns the document stored under key.
func (d *Documents) Document(key string) (json.RawMessage, bool) { return d.docs.Get(key) }

// DocumentKeys returns the keys that start with prefix, in order.
func (d *Documents) DocumentKeys(prefix string) []string {
	var out []string

	keys := d.docs.Keys()
	slices.Sort(keys)

	for _, k := range keys {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}

	return out
}
