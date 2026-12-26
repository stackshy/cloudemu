package cosmosdb

import (
	"context"
	"fmt"
	"maps"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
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
		m.emitMetric(name, map[string]float64{metricRequests: 1, metricRequestUnits: float64(max(1, len(stored)))})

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
		if err := td.checkUniqueKeys(keys, writes); err != nil {
			return nil, err
		}
	}

	stored := make([]map[string]any, 0, len(writes))

	for _, w := range writes {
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
	return cerrors.NewReason(cerrors.FailedPrecondition, driver.CosmosPreconditionFailed,
		"One of the specified pre-condition is not met.")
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
			if _, err := m.existing(td, w.key, ifMatch); err != nil {
				return nil, err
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
