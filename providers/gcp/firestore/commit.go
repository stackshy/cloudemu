package firestore

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/internal/itemindex"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

var _ driver.FirestoreDocuments = (*Mock)(nil)

// maxResourceIDBytes is the longest collection or document id.
const maxResourceIDBytes = 1500

var (
	reservedID  = regexp.MustCompile(`^__.*__$`)
	datastoreID = regexp.MustCompile(`^__id\d+__$`)
)

// batch is a set of writes being checked: each write sees the ones before it,
// and none is stored until apply.
type batch struct {
	m                 *Mock
	project, database string
	now               time.Time
	order             []driver.FirestoreDocument
	staged            map[driver.FirestoreDocument]map[string]any // nil for a deleted document
}

// Commit checks the transaction, stages every write against the state and the
// writes before it, and stores them all, under one hold of the lock.
func (m *Mock) Commit(ctx context.Context, commit driver.FirestoreCommit) (*driver.FirestoreCommitResult, error) {
	res, counts, err := m.commit(&commit)
	if err != nil {
		return nil, err
	}

	counts.emit(ctx, m)

	return res, nil
}

// commit is Commit under the lock, with the counts to report once it is
// released.
func (m *Mock) commit(commit *driver.FirestoreCommit) (res *driver.FirestoreCommitResult, counts writeCounts, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	writes, err := m.checkedWrites(commit.Project, commit.Database, commit.Writes)
	if err != nil {
		return nil, nil, err
	}

	err = m.endTransaction(commit, databaseKey(commit.Project, commit.Database))
	if err != nil {
		return nil, nil, err
	}

	b := m.newBatch(commit.Project, commit.Database, m.commitTime())
	res = &driver.FirestoreCommitResult{CommitTime: b.now, Results: make([]driver.FirestoreWriteResult, len(writes))}

	for i := range writes {
		if res.Results[i], err = b.stage(&writes[i]); err != nil {
			return nil, nil, err
		}
	}

	counts = writeCounts{}
	b.apply(counts)

	return res, counts, nil
}

// BatchWrite stores each write that passes its own checks. One request may not
// write a document twice.
func (m *Mock) BatchWrite(
	ctx context.Context, project, database string, writes []driver.FirestoreWrite,
) (*driver.FirestoreCommitResult, error) {
	writes, err := m.batchedWrites(project, database, writes)
	if err != nil {
		return nil, err
	}

	res, counts := m.batchWrite(project, database, writes)
	counts.emit(ctx, m)

	return res, nil
}

// batchedWrites checks the documents a batch names, each of which may be
// written once.
func (m *Mock) batchedWrites(project, database string, writes []driver.FirestoreWrite) ([]driver.FirestoreWrite, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	writes, err := m.checkedWrites(project, database, writes)
	if err != nil {
		return nil, err
	}

	seen := make(map[driver.FirestoreDocument]bool, len(writes))

	for i := range writes {
		doc := writes[i].FirestoreDocument
		if seen[doc] {
			return nil, cerrors.New(cerrors.InvalidArgument,
				"Cannot write to the same document more than once in a batch: "+documentName(project, database, doc))
		}

		seen[doc] = true
	}

	return writes, nil
}

// checkedWrites checks the database and the names of writes and returns them
// with their documents. Caller must hold m.mu.
func (m *Mock) checkedWrites(project, database string, writes []driver.FirestoreWrite) ([]driver.FirestoreWrite, error) {
	if err := checkWriteArrays(writes); err != nil {
		return nil, err
	}

	if err := m.checkDatabase(project, database); err != nil {
		return nil, err
	}

	return namedWrites(project, database, writes)
}

func (m *Mock) batchWrite(
	project, database string, writes []driver.FirestoreWrite,
) (*driver.FirestoreCommitResult, writeCounts) {
	m.mu.Lock()
	defer m.mu.Unlock()

	counts := writeCounts{}
	res := &driver.FirestoreCommitResult{CommitTime: m.commitTime(), Results: make([]driver.FirestoreWriteResult, len(writes))}

	for i := range writes {
		b := m.newBatch(project, database, res.CommitTime)

		r, err := b.stage(&writes[i])
		if err != nil {
			res.Results[i].Err = err
			continue
		}

		b.apply(counts)

		res.Results[i] = r
	}

	return res, counts
}

// commitTime is the time stamped on a commit. Firestore times have microsecond
// precision and strictly increase, even under a frozen clock or one behind the
// restored state. Caller must hold m.mu.
func (m *Mock) commitTime() time.Time {
	now := m.now()
	if !now.After(m.lastCommit) {
		now = m.lastCommit.Add(time.Microsecond)
	}

	m.lastCommit = now

	return now
}

// ReadTime is the time of a read made now, no earlier than the last commit.
//
//cloudemu:nointercept the clock reading of a request that made its own driver call
func (m *Mock) ReadTime() time.Time {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.readTime()
}

// readTime is ReadTime for a caller that holds m.mu.
func (m *Mock) readTime() time.Time {
	if now := m.now(); now.After(m.lastCommit) {
		return now
	}

	return m.lastCommit
}

func (m *Mock) now() time.Time { return m.opts.Clock.Now().UTC().Truncate(time.Microsecond) }

// document returns the stored item of a document, or nil when it does not
// exist. One whose TTL has passed is removed. Caller must hold m.mu for writing
// and not change the item.
func (m *Mock) document(table, id string) map[string]any {
	cd, ok := m.collections[table]
	if !ok {
		return nil
	}

	key := docKey(cd.config, map[string]any{firestorevalue.KeyID: id})

	item, ok := cd.items.Get(key)
	if !ok {
		return nil
	}

	if m.isItemExpired(cd, item) {
		cd.items.Delete(key)
		return nil
	}

	return item
}

func (m *Mock) newBatch(project, database string, now time.Time) *batch {
	return &batch{m: m, project: project, database: database, now: now, staged: map[driver.FirestoreDocument]map[string]any{}}
}

func (b *batch) table(collection string) string {
	return tableName(databaseKey(b.project, b.database), collection)
}

// current is a document as the next write of the batch sees it.
func (b *batch) current(doc driver.FirestoreDocument) map[string]any {
	if item, ok := b.staged[doc]; ok {
		return item
	}

	return b.m.document(b.table(doc.Collection), doc.ID)
}

// stage checks one write and computes its document.
func (b *batch) stage(w *driver.FirestoreWrite) (driver.FirestoreWriteResult, error) {
	var res driver.FirestoreWriteResult

	if w.Kind != driver.FirestoreDelete {
		if err := validateDocument(w.FirestoreDocument); err != nil {
			return res, err
		}
	}

	existing := b.current(w.FirestoreDocument)
	if err := checkPrecondition(w.Precondition, existing, documentName(b.project, b.database, w.FirestoreDocument)); err != nil {
		return res, err
	}

	if err := checkFields(w); err != nil {
		return res, err
	}

	if w.Kind != driver.FirestoreDelete {
		res.Item = updatedItem(existing, w)
		res.TransformResults = applyTransforms(res.Item, existing, w.Transforms, b.now)

		stampTimes(res.Item, existing, b.now)
	}

	if _, seen := b.staged[w.FirestoreDocument]; !seen {
		b.order = append(b.order, w.FirestoreDocument)
	}

	b.staged[w.FirestoreDocument] = res.Item

	return res, nil
}

// apply stores the staged documents, creating a collection with its first
// document.
func (b *batch) apply(counts writeCounts) {
	for _, doc := range b.order {
		table, item := b.table(doc.Collection), b.staged[doc]
		cd, ok := b.m.collections[table]

		if item == nil {
			if ok {
				b.m.applyTransactDeletes(cd, []map[string]any{{firestorevalue.KeyID: doc.ID}})
			}

			counts[writeCount{metricDeletes, table}]++

			continue
		}

		if !ok {
			cd = newCollection(&driver.TableConfig{Name: table, PartitionKey: firestorevalue.KeyID})
			b.m.collections[table] = cd
		}

		b.m.applyTransactPuts(cd, []map[string]any{item})

		counts[writeCount{metricWrites, table}]++
	}
}

func newCollection(cfg *driver.TableConfig) *collectionData {
	return &collectionData{config: *cfg, items: itemindex.NewItems[map[string]any](itemindex.Views(cfg))}
}

// writeCount is one metric of one collection; writeCounts how much a commit
// adds to each, reported once the lock is released.
type writeCount struct{ metric, table string }

type writeCounts map[writeCount]int

func (c writeCounts) emit(ctx context.Context, m *Mock) {
	for k, n := range c {
		m.emitMetric(ctx, k.metric, float64(n), map[string]string{labelCollection: k.table})
	}
}

// updatedItem is the document an update or transform writes, before its
// transforms. Without a mask an update replaces the document; one that only
// carries transforms keeps the stored fields, like a transform.
func updatedItem(existing map[string]any, w *driver.FirestoreWrite) map[string]any {
	item := map[string]any{}

	if w.Mask != nil || (len(w.Transforms) > 0 && len(w.Fields) == 0) {
		for k, v := range existing {
			item[k] = v
		}

		for _, path := range w.Mask {
			if v, ok := nestedField(w.Fields, path); ok {
				setNestedField(item, path, v)
			} else {
				deleteNestedField(item, path)
			}
		}
	} else {
		for k, v := range w.Fields {
			item[k] = v
		}
	}

	item[firestorevalue.KeyID] = w.ID

	return item
}

// stampTimes sets the commit times of a document about to be stored. An
// existing document keeps its create time.
func stampTimes(item, existing map[string]any, now time.Time) {
	item[firestorevalue.KeyCreateTime] = now
	if created, ok := existing[firestorevalue.KeyCreateTime].(time.Time); ok {
		item[firestorevalue.KeyCreateTime] = created
	}

	item[firestorevalue.KeyUpdateTime] = now
}

// checkPrecondition compares a write's precondition with the document it
// targets, nil when there is none.
func checkPrecondition(pc *driver.FirestorePrecondition, existing map[string]any, name string) error {
	if pc == nil {
		return nil
	}

	exists := existing != nil

	if pc.Exists != nil && *pc.Exists != exists {
		if exists {
			return cerrors.New(cerrors.AlreadyExists, "document already exists: "+name)
		}

		return cerrors.New(cerrors.NotFound, "no document to update: "+name)
	}

	if pc.UpdateTime != nil && (!exists || !updateTime(existing).Equal(*pc.UpdateTime)) {
		return cerrors.New(cerrors.FailedPrecondition, "document update time mismatch: "+name)
	}

	return nil
}

// checkFields rejects a transform write without transforms and an empty field
// path.
func checkFields(w *driver.FirestoreWrite) error {
	if w.Kind == driver.FirestoreTransformOnly && len(w.Transforms) == 0 {
		return cerrors.New(cerrors.InvalidArgument, "a transform must list at least one field transform")
	}

	empty := slices.ContainsFunc(w.Mask, func(path []string) bool { return len(path) == 0 }) ||
		slices.ContainsFunc(w.Transforms, func(t driver.FirestoreTransform) bool { return len(t.Path) == 0 })
	if empty {
		return cerrors.New(cerrors.InvalidArgument, "a field path must not be empty")
	}

	return nil
}

// validateDocument applies the id rules to every segment of a document's path.
func validateDocument(doc driver.FirestoreDocument) error {
	for _, id := range append(strings.Split(doc.Collection, "/"), doc.ID) {
		switch {
		case id == "." || id == "..":
			return cerrors.Newf(cerrors.InvalidArgument, "Resource id %q is invalid.", id)
		case len(id) > maxResourceIDBytes:
			return cerrors.Newf(cerrors.InvalidArgument, "Resource id is longer than %d bytes.", maxResourceIDBytes)
		case reservedID.MatchString(id) && !datastoreID.MatchString(id):
			return cerrors.Newf(cerrors.InvalidArgument, "Resource id %q is invalid because it is reserved.", id)
		}
	}

	return nil
}

// tableName is the collection's key in the store, databaseKey plus its path.
func tableName(database, collection string) string { return database + tableSep + collection }

func documentName(project, database string, doc driver.FirestoreDocument) string {
	return "projects/" + project + "/databases/" + database + "/documents/" + doc.Collection + "/" + doc.ID
}
