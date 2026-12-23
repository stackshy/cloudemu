package cloudfunctions

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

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

// PutDocument stores doc under key, replacing any previous one.
func (d *Documents) PutDocument(key string, doc json.RawMessage) { d.docs.Set(key, doc) }

// Document returns the document stored under key.
func (d *Documents) Document(key string) (json.RawMessage, bool) { return d.docs.Get(key) }

// DeleteDocument removes the document stored under key.
func (d *Documents) DeleteDocument(key string) { d.docs.Delete(key) }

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
