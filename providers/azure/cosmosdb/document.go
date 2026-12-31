package cosmosdb

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/itemindex"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

var _ driver.CosmosDocuments = (*Mock)(nil)

// The system properties a write stamps on a document.
const (
	etagAttr      = "_etag"
	timestampAttr = "_ts"
)

// docWrite is one change of a container: the document to store under an item
// key, or a delete when doc is nil.
type docWrite struct {
	key string
	doc map[string]any
}

// container returns the data of a container.
func (m *Mock) container(name string) (*tableData, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	td, exists := m.tables[name]
	if !exists {
		return nil, cerrors.Newf(cerrors.NotFound, "container %s not found", name)
	}

	return td, nil
}

// write is the one way documents change. plan reads the container and returns
// the changes; it runs under the container's write lock together with the unique
// key check and the writes, so either all of them apply or none. The metrics
// and the function triggers follow once the lock is released.
func (m *Mock) write(ctx context.Context, name string, plan func(td *tableData) ([]docWrite, error)) error {
	td, err := m.container(name)
	if err != nil {
		return err
	}

	stored, err := m.applyWrites(td, name, plan)
	if err != nil {
		return err
	}

	lifecycle.Defer(ctx, func(ctx context.Context) {
		m.emitMetric(ctx, name, map[string]float64{metricRequests: 1, metricRequestUnits: float64(max(1, len(stored)))})

		for _, doc := range stored {
			m.dispatchFunctionTrigger(ctx, name, doc)
		}
	})

	return nil
}

// applyWrites plans and applies the changes under the container's lock. It
// returns copies of the documents it stored.
func (m *Mock) applyWrites(td *tableData, name string, plan func(td *tableData) ([]docWrite, error)) ([]map[string]any, error) {
	td.mu.Lock()
	defer td.mu.Unlock()

	writes, err := plan(td)
	if err != nil {
		return nil, err
	}

	if keys := m.meta.ContainerSettings(name).UniqueKeys; len(keys) > 0 {
		if err := m.checkUniqueKeys(td, keys, writes); err != nil {
			return nil, err
		}
	}

	stored := make([]map[string]any, 0, len(writes))

	for _, w := range writes {
		m.reapLocked(td, w.key)

		old, hadOld := td.items.Get(w.key)

		if w.doc == nil {
			td.items.Delete(w.key)

			if hadOld {
				m.recordStreamRemove(td, old)
			}

			continue
		}

		m.stamp(w.doc)
		td.items.Set(w.key, w.doc)
		m.recordStreamEvent(td, old, w.doc, hadOld)

		stored = append(stored, maps.Clone(w.doc))
	}

	return stored, nil
}

// stamp sets the system properties of a write: a new _etag and the write time.
// The _etag has the shape of a real one, an ever growing number and the write
// time in hex. The number is the shared id counter, which a restore never moves
// back, so an _etag handed out before a restore names no later write.
func (m *Mock) stamp(doc map[string]any) {
	ts := m.opts.Clock.Now().Unix()

	doc[etagAttr] = fmt.Sprintf(`"%s-0000-0100-0000-%08x0000"`, idgen.GenerateID(""), ts)
	doc[timestampAttr] = ts
}

// putWrite is the change that stores a copy of item.
func putWrite(td *tableData, item map[string]any) docWrite {
	doc := maps.Clone(item)
	if doc == nil {
		doc = map[string]any{}
	}

	return docWrite{key: itemKey(&td.config, item), doc: doc}
}

// live returns the document under an item key, unless its TTL has passed.
func (m *Mock) live(td *tableData, key string) (map[string]any, bool) {
	doc, ok := td.items.Get(key)

	return doc, ok && !m.isItemExpired(td, doc)
}

// existing returns the document a write addresses, once its _etag satisfies
// ifMatch.
func (m *Mock) existing(td *tableData, key, ifMatch string) (map[string]any, error) {
	doc, ok := m.live(td, key)
	if !ok {
		return nil, cerrors.New(cerrors.NotFound, "Entity with the specified id does not exist in the system.")
	}

	if etag, _ := doc[etagAttr].(string); ifMatch != "" && ifMatch != "*" && ifMatch != etag {
		return nil, preconditionFailed()
	}

	return doc, nil
}

func preconditionFailed() error {
	return cerrors.NewReason(cerrors.Aborted, driver.CosmosPreconditionFailed,
		"One of the specified pre-condition is not met.")
}

// CheckDocumentSize refuses a document body over the item size limit.
//
//cloudemu:nointercept check before the intercepted WriteDocument
func (*Mock) CheckDocumentSize(size int) error {
	if size > driver.CosmosMaxDocumentBytes {
		return cerrors.NewReason(cerrors.InvalidArgument, driver.CosmosDocumentTooLarge, "Request size is too large")
	}

	return nil
}

// partitionKeyOf returns the partition key attribute of a container.
func (m *Mock) partitionKeyOf(container string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	td, ok := m.tables[container]
	if !ok {
		return "", cerrors.Newf(cerrors.NotFound, "container %s not found", container)
	}

	return cmp.Or(td.config.PartitionKey, idAttr), nil
}

// CheckNewDocument refuses a document without an id, or with another partition
// key than the request names. A document without the partition key is accepted.
//
//cloudemu:nointercept check before the intercepted WriteDocument
func (m *Mock) CheckNewDocument(container string, doc map[string]any, partitionKey *string) error {
	if _, ok := doc[idAttr]; !ok {
		return cerrors.New(cerrors.InvalidArgument, "item must contain an id field")
	}

	attr, err := m.partitionKeyOf(container)
	if err != nil {
		return err
	}

	if value, ok := doc[attr]; ok && partitionKey != nil && fmt.Sprintf("%v", value) != *partitionKey {
		return cerrors.New(cerrors.InvalidArgument,
			"PartitionKey extracted from document doesn't match the one specified in the header")
	}

	return nil
}

// CheckReplacement refuses a document that would move to another partition,
// which would leave the old one behind. With the id as partition key the
// request already names the partition.
//
//cloudemu:nointercept check before the intercepted WriteDocument
func (m *Mock) CheckReplacement(container string, doc map[string]any, partitionKey string) error {
	attr, err := m.partitionKeyOf(container)
	if err != nil {
		return err
	}

	if value, ok := doc[attr]; ok && attr != idAttr && fmt.Sprintf("%v", value) != partitionKey {
		return cerrors.New(cerrors.InvalidArgument,
			"Partition key provided either doesn't correspond to definition in the collection "+
				"or doesn't match partition key field values specified in the document.")
	}

	return nil
}

// WriteDocument creates or replaces a document.
func (m *Mock) WriteDocument(
	ctx context.Context, container string, doc map[string]any, mode driver.CosmosWriteMode, ifMatch string,
) (stored map[string]any, created bool, err error) {
	err = m.write(ctx, container, func(td *tableData) ([]docWrite, error) {
		w := putWrite(td, doc)
		_, exists := m.live(td, w.key)
		created = !exists

		if mode == driver.CosmosCreate && exists {
			return nil, cerrors.New(cerrors.AlreadyExists, "Resource with specified id or name already exists.")
		}

		if mode == driver.CosmosReplace || (exists && ifMatch != "") {
			if _, matchErr := m.existing(td, w.key, ifMatch); matchErr != nil {
				return nil, matchErr
			}
		}

		stored = w.doc

		return []docWrite{w}, nil
	})
	if err != nil {
		return nil, false, err
	}

	return maps.Clone(stored), created, nil
}

// DeleteDocument deletes a document.
func (m *Mock) DeleteDocument(
	ctx context.Context, container string, key map[string]any, ifMatch string,
) (map[string]any, error) {
	var deleted map[string]any

	err := m.write(ctx, container, func(td *tableData) ([]docWrite, error) {
		k := itemKey(&td.config, key)

		doc, err := m.existing(td, k, ifMatch)
		if err != nil {
			return nil, err
		}

		deleted = maps.Clone(doc)

		return []docWrite{{key: k}}, nil
	})

	return deleted, err
}

// uniqueRangeChunk is how many documents a unique key lookup reads at a time.
const uniqueRangeChunk = 4

// checkUniqueKeys enforces the container's unique keys on writes, before they
// are stored. Real Cosmos scopes a unique key constraint to a single
// partition-key value, so only documents sharing a partition collide; a
// document missing one of the constraint's paths never does (real Cosmos
// ignores an unset property when checking uniqueness, rather than treating it
// as a matching null). The caller holds td.mu.
func (m *Mock) checkUniqueKeys(td *tableData, keys [][]string, writes []docWrite) error {
	final := make(map[string]map[string]any, len(writes))
	for _, w := range writes {
		final[w.key] = w.doc
	}

	for _, paths := range keys {
		view := td.uniqueView(paths)
		taken := make(map[string]bool, len(final))

		for _, doc := range final {
			tuple, ok := uniqueTuple(td.config.PartitionKey, paths, doc)
			if !ok {
				continue
			}

			if taken[tuple] || m.holdsTuple(td, view, tuple, final) {
				return cerrors.New(cerrors.AlreadyExists, "unique index constraint violation")
			}

			taken[tuple] = true
		}
	}

	return nil
}

// holdsTuple reports whether a live document that the writes leave alone has
// the tuple.
func (m *Mock) holdsTuple(td *tableData, view, tuple string, writes map[string]map[string]any) bool {
	held := false

	td.items.RangeViewFrom(view, tuple, uniqueRangeChunk, func(entry string, doc map[string]any) bool {
		if !strings.HasPrefix(entry, tuple) {
			return false
		}

		_, written := writes[itemKey(&td.config, doc)]
		held = !written && !m.isItemExpired(td, doc)

		return !held
	})

	return held
}

// uniqueView returns the name of the view that orders the documents by a
// unique key, so that a write looks up its tuple instead of reading the whole
// container. The first write after the key was set adds the view.
func (td *tableData) uniqueView(paths []string) string {
	name := "unique key " + strings.Join(paths, ",")
	if td.items.HasView(name) {
		return name
	}

	partitionKey := td.config.PartitionKey

	td.items.AddView(name, func(key string, doc map[string]any) (string, bool) {
		tuple, ok := uniqueTuple(partitionKey, paths, doc)

		return tuple + key, ok
	})

	return name
}

// uniqueTuple encodes the partition of a document and its values of a unique
// key. No tuple is the prefix of another one.
func uniqueTuple(partitionKey string, paths []string, doc map[string]any) (string, bool) {
	vals := make([]any, 0, len(paths)+1)

	if partitionKey == "" {
		vals = append(vals, "")
	} else {
		vals = append(vals, fmt.Sprintf("%v", doc[partitionKey]))
	}

	for _, p := range paths {
		v, ok := uniqueKeyValue(doc, p)
		if !ok {
			return "", false
		}

		vals = append(vals, fmt.Sprintf("%v", v))
	}

	return itemindex.Key(vals...), true
}

// uniqueKeyValue walks a Cosmos property path ("/a/b") over nested maps.
func uniqueKeyValue(item map[string]any, path string) (any, bool) {
	var cur any = item

	for _, seg := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}

		v, ok := m[seg]
		if !ok {
			return nil, false
		}

		cur = v
	}

	return cur, true
}
