package cloudfunctions

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

// Generation is the generation of a function, which decides the API version
// it is managed through.
type Generation string

// The generations of a function.
const (
	Gen1 Generation = "gen1"
	Gen2 Generation = "gen2"
)

// DocumentKey is the key of the document of the function named name
// ("projects/{p}/locations/{l}/functions/{f}").
func (g Generation) DocumentKey(name string) string { return string(g) + "/" + name }

// DocumentWrite is the last step of a create or an update of a function: it
// stores the API document of the deployed function.
type DocumentWrite struct {
	Generation Generation
	// Name is "projects/{p}/locations/{l}/functions/{f}".
	Name string
	// Verb is "create" or "update".
	Verb     string
	Document json.RawMessage
	// Stages are the deploy stages the operation of a 2nd gen function reports.
	Stages []string
}

// DocumentDelete is the last step of a delete of a function.
type DocumentDelete struct {
	Generation Generation
	Name       string
	Stages     []string
}

// Documents keeps the API resources of functions that the portable driver has
// no fields for (2nd gen functions, 1st gen trigger and deploy metadata), so
// they are snapshotted with the functions they describe.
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
func (d *Documents) WriteFunctionDocument(_ context.Context, w DocumentWrite) error {
	d.docs.Set(w.Generation.DocumentKey(w.Name), slices.Clone(w.Document))

	return nil
}

// DeleteFunctionDocument removes the document of a function. A function made
// through the Go library has none, which is not an error.
func (d *Documents) DeleteFunctionDocument(_ context.Context, del DocumentDelete) error {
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
