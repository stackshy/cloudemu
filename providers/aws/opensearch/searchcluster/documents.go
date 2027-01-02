package searchcluster

import (
	"encoding/json"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/searchengine"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// minSweep is the fewest tombstones that start a sweep of the expired ones.
const minSweep = 1000

// WriteOptions are the conditions of a document write.
type WriteOptions struct {
	// Create fails the write when the document exists.
	Create bool
	// IfSeqNo and IfPrimaryTerm make the write conditional on the stored
	// document; they are set together.
	IfSeqNo, IfPrimaryTerm *int64
}

// IndexDocument stores a document. An empty id gets a generated one, and a
// missing index is created.
func (c *Cluster) IndexDocument(name, id string, source []byte, o WriteOptions) (*driver.WriteResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.indexDocument(name, id, source, o)
}

func (c *Cluster) indexDocument(name, id string, source []byte, o WriteOptions) (*driver.WriteResult, error) {
	if id == "" {
		id = randomID(autoIDBytes)
		o.Create = true
	}

	if err := searchengine.ValidateDocumentID(id); err != nil {
		return nil, err
	}

	if err := o.validate(); err != nil {
		return nil, err
	}

	src, err := searchengine.ParseSource(source)
	if err != nil {
		return nil, err
	}

	x, err := c.writable(name)
	if err != nil {
		return nil, err
	}

	if cerr := x.checkConditions(id, o); cerr != nil {
		return nil, cerr
	}

	data, mapping, sch, err := x.IndexSource(id, src)
	if err != nil {
		return nil, err
	}

	if sch != nil {
		x.Mapping, x.Schema = mapping, sch
	}

	result := driver.ResultUpdated
	if x.Docs[id] == nil {
		result = driver.ResultCreated
	}

	doc := &searchengine.Document{
		ID: id, Source: searchengine.CompactSource(source), Version: x.nextVersion(id, c.clock.Now()), Seq: x.nextSeq, Fields: data,
	}
	x.nextSeq++
	x.Docs[id] = doc
	delete(x.deleted, id)

	return c.writeResult(x, id, doc.Version, doc.Seq, result), nil
}

// writable returns the index a write addresses, creating it when missing.
func (c *Cluster) writable(name string) (*index, error) {
	if x := c.indexes[name]; x != nil {
		return x, nil
	}

	if err := c.createIndex(name, nil); err != nil {
		return nil, err
	}

	return c.indexes[name], nil
}

// nextVersion continues the version count of the stored or recently deleted
// document.
func (x *index) nextVersion(id string, now time.Time) int64 {
	if d := x.Docs[id]; d != nil {
		return d.Version + 1
	}

	if t, ok := x.deleted[id]; ok && !x.forgotten(t, now) {
		return t.version + 1
	}

	return 1
}

// forgotten reports whether the version of a deleted document is older than
// index.gc_deletes. OpenSearch counts in milliseconds.
func (x *index) forgotten(t tombstone, now time.Time) bool {
	keep, _ := x.GCDeletes() // the setting was checked when it was set

	return now.Sub(t.at).Milliseconds() > keep.Milliseconds()
}

// validate checks that the two halves of a condition are set together.
func (o WriteOptions) validate() error {
	if (o.IfSeqNo == nil) != (o.IfPrimaryTerm == nil) {
		return driver.NewSearchError(cerrors.InvalidArgument, "action_request_validation_exception",
			"Validation Failed: 1: ifSeqNo and ifPrimaryTerm must be set together;", driver.SearchFailure{})
	}

	return nil
}

func (x *index) checkConditions(id string, o WriteOptions) error {
	d := x.Docs[id]

	if o.Create && d != nil {
		return x.conflict("[%s]: version conflict, document already exists (current version [%d])", id, d.Version)
	}

	if o.IfSeqNo == nil {
		return nil
	}

	if d == nil {
		return x.conflict("[%s]: version conflict, required seqNo [%d], primary term [%d]. but no document was found",
			id, *o.IfSeqNo, *o.IfPrimaryTerm)
	}

	if d.Seq != *o.IfSeqNo || *o.IfPrimaryTerm != searchengine.PrimaryTerm {
		return x.conflict("[%s]: version conflict, required seqNo [%d], primary term [%d]. current document has seqNo [%d] and primary term [%d]",
			id, *o.IfSeqNo, *o.IfPrimaryTerm, d.Seq, searchengine.PrimaryTerm)
	}

	return nil
}

func (c *Cluster) writeResult(x *index, id string, version, seq int64, result string) *driver.WriteResult {
	return &driver.WriteResult{
		Index: x.Name, Type: c.Version().DocType(), ID: id, Version: version, Result: result,
		Shards: driver.ShardResult{Total: 1 + x.Replicas(), Successful: 1 + c.profile.assignedReplicas(x)},
		SeqNo:  seq, PrimaryTerm: searchengine.PrimaryTerm,
	}
}

// GetDocument returns a document with the parts of its source that filter
// selects. Found is false when only the document is missing.
func (c *Cluster) GetDocument(name, id string, filter driver.SourceFilter) (*driver.GetResult, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	x := c.indexes[name]
	if x == nil {
		return nil, indexNotFound(name)
	}

	out := &driver.GetResult{Index: name, Type: c.Version().DocType(), ID: id}

	if d := x.Docs[id]; d != nil {
		version, seq, term := d.Version, d.Seq, int64(searchengine.PrimaryTerm)
		out.Found, out.Version, out.SeqNo, out.PrimaryTerm = true, &version, &seq, &term

		var err error
		if out.Source, err = searchengine.ApplySource(filter, d.Source); err != nil {
			return nil, err
		}
	}

	return out, nil
}

// GetSource returns the source of a document. A document that is missing, or of
// which the filter leaves out the whole source, is an error.
func (c *Cluster) GetSource(name, id string, filter driver.SourceFilter) (json.RawMessage, error) {
	res, err := c.GetDocument(name, id, filter)
	if err != nil {
		return nil, err
	}

	if !res.Found || res.Source == nil {
		return nil, driver.NewSearchError(cerrors.NotFound, driver.TypeResourceNotFound,
			"Document not found ["+name+"]/["+id+"]", driver.SearchFailure{})
	}

	return res.Source, nil
}

// DeleteDocument deletes a document. Deleting a missing one returns the
// "not_found" result, not an error.
func (c *Cluster) DeleteDocument(name, id string, o WriteOptions) (*driver.WriteResult, error) {
	if err := searchengine.RequireDocumentID(id); err != nil {
		return nil, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	return c.deleteDocument(name, id, o)
}

func (c *Cluster) deleteDocument(name, id string, o WriteOptions) (*driver.WriteResult, error) {
	if err := o.validate(); err != nil {
		return nil, err
	}

	x := c.indexes[name]
	if x == nil {
		return nil, indexNotFound(name)
	}

	if err := x.checkConditions(id, o); err != nil {
		return nil, err
	}

	result := driver.ResultNotFound
	if x.Docs[id] != nil {
		result = driver.ResultDeleted
	}

	version := x.remove(id, c.clock.Now())

	return c.writeResult(x, id, version, x.nextSeq-1, result), nil
}

// remove drops a document, leaving a tombstone, and returns the version of the
// delete.
func (x *index) remove(id string, now time.Time) int64 {
	version := x.nextVersion(id, now)
	x.nextSeq++

	delete(x.Docs, id)

	x.sweep(now)
	x.deleted[id] = tombstone{version: version, at: now}

	return version
}

// sweep drops the expired tombstones once their number has doubled since the
// last sweep, so many deletes in a row do not each walk through all of them.
func (x *index) sweep(now time.Time) {
	if len(x.deleted) < max(x.sweepAt, minSweep) {
		return
	}

	for id, t := range x.deleted {
		if x.forgotten(t, now) {
			delete(x.deleted, id)
		}
	}

	x.sweepAt = 2 * len(x.deleted)
}

// UpdateDocument merges a partial document into a stored one, or stores the
// upsert document when it is missing.
func (c *Cluster) UpdateDocument(name, id string, body []byte, o WriteOptions) (*driver.WriteResult, error) {
	if err := searchengine.RequireDocumentID(id); err != nil {
		return nil, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	return c.updateDocument(name, id, body, o)
}

func (c *Cluster) updateDocument(name, id string, body []byte, o WriteOptions) (*driver.WriteResult, error) {
	if err := o.validate(); err != nil {
		return nil, err
	}

	u, err := searchengine.ParseUpdate(body)
	if err != nil {
		return nil, err
	}

	if o.IfSeqNo != nil {
		err = u.CheckConditional()
	}

	if err != nil {
		return nil, err
	}

	// An update creates a missing index even when it then finds no document.
	x, err := c.writable(name)
	if err != nil {
		return nil, err
	}

	if x.Docs[id] == nil {
		return c.insertUpdate(x, id, u)
	}

	if cerr := x.checkConditions(id, o); cerr != nil {
		return nil, cerr
	}

	d := x.Docs[id]

	next, noop, err := u.Merge(d.Source)
	if err != nil {
		return nil, err
	}

	if noop {
		res := c.writeResult(x, id, d.Version, d.Seq, driver.ResultNoop)
		res.Shards = driver.ShardResult{}

		return res, nil
	}

	return c.storeObject(name, id, next)
}

// insertUpdate handles an update of a missing document.
func (c *Cluster) insertUpdate(x *index, id string, u *searchengine.UpdateRequest) (*driver.WriteResult, error) {
	if doc := u.Insert(); doc != nil {
		return c.storeObject(x.Name, id, doc)
	}

	return nil, x.documentMissing(id)
}

func (c *Cluster) storeObject(name, id string, doc map[string]any) (*driver.WriteResult, error) {
	source, err := searchengine.EncodeJSON(doc)
	if err != nil {
		return nil, err
	}

	return c.indexDocument(name, id, source, WriteOptions{})
}

// MultiGet reads several documents. A document that cannot be read does not stop
// the others.
func (c *Cluster) MultiGet(in *driver.MultiGetInput) ([]driver.MultiGetItem, error) {
	docs, err := searchengine.ParseMultiGet(in)
	if err != nil {
		return nil, err
	}

	out := make([]driver.MultiGetItem, 0, len(docs))

	for i := range docs {
		d := &docs[i]
		item := driver.MultiGetItem{Index: d.Index, ID: d.ID}
		item.Result, item.Err = c.GetDocument(d.Index, d.ID, d.Source)
		out = append(out, item)
	}

	return out, nil
}
