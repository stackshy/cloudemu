package searchengine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"time"
)

const (
	maxIDBytes = 512
	docType    = "_doc"

	// tombstoneTTL is index.gc_deletes: how long a deleted document's version is
	// remembered.
	tombstoneTTL = 60 * time.Second
	// maxTombstones triggers a sweep of the expired ones.
	maxTombstones = 1000

	resultCreated  = "created"
	resultUpdated  = "updated"
	resultDeleted  = "deleted"
	resultNotFound = "not_found"
	resultNoop     = "noop"
)

// ShardResult is the "_shards" object of a write.
type ShardResult struct {
	Total      int `json:"total"`
	Successful int `json:"successful"`
	Failed     int `json:"failed"`
}

// WriteResult is the answer to a document write.
type WriteResult struct {
	Index       string      `json:"_index"`
	Type        string      `json:"_type,omitempty"`
	ID          string      `json:"_id"`
	Version     int64       `json:"_version"`
	Result      string      `json:"result"`
	Shards      ShardResult `json:"_shards"`
	SeqNo       int64       `json:"_seq_no"`
	PrimaryTerm int64       `json:"_primary_term"`
}

// Status is the HTTP status of the write.
func (r *WriteResult) Status() int {
	switch r.Result {
	case resultCreated:
		return http.StatusCreated
	case resultNotFound:
		return http.StatusNotFound
	default:
		return http.StatusOK
	}
}

// WriteOptions are the conditions of a document write.
type WriteOptions struct {
	// Create fails the write when the document exists.
	Create bool
	// IfSeqNo and IfPrimaryTerm make the write conditional on the stored
	// document; they are set together.
	IfSeqNo, IfPrimaryTerm *int64
}

// GetResult is a stored document.
type GetResult struct {
	Index       string          `json:"_index"`
	Type        string          `json:"_type,omitempty"`
	ID          string          `json:"_id"`
	Version     *int64          `json:"_version,omitempty"`
	SeqNo       *int64          `json:"_seq_no,omitempty"`
	PrimaryTerm *int64          `json:"_primary_term,omitempty"`
	Found       bool            `json:"found"`
	Source      json.RawMessage `json:"_source,omitempty"`
}

func (c *Cluster) docType() string {
	if ParseVersion(c.profile.Load().EngineVersion).HasTypes() {
		return docType
	}

	return ""
}

// IndexDocument stores a document. An empty id gets a generated one, and a
// missing index is created.
func (c *Cluster) IndexDocument(name, id string, source []byte, o WriteOptions) (*WriteResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.indexDocument(name, id, source, o)
}

func (c *Cluster) indexDocument(name, id string, source []byte, o WriteOptions) (*WriteResult, error) {
	if id == "" {
		id = randomID(autoIDBytes)
		o.Create = true
	}

	if len(id) > maxIDBytes {
		return nil, badRequest(typeValidation, "Validation Failed: 1: id [%s] is too long, must be no longer than %d bytes but was: %d;",
			id, maxIDBytes, len(id))
	}

	src, err := parseSource(source)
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

	data, mapping, sch, err := x.indexSource(id, src)
	if err != nil {
		return nil, err
	}

	if sch != nil {
		x.mapping, x.schema = mapping, sch
	}

	result := resultUpdated
	if x.docs[id] == nil {
		result = resultCreated
	}

	doc := &document{id: id, source: compactSource(source), version: x.nextVersion(id, c.clock.Now()), seq: x.nextSeq, data: data}
	x.nextSeq++
	x.docs[id] = doc
	delete(x.deleted, id)

	return c.writeResult(x, id, doc.version, doc.seq, result), nil
}

// compactSource copies a document without its insignificant whitespace.
func compactSource(source []byte) json.RawMessage {
	var buf bytes.Buffer
	if err := json.Compact(&buf, source); err != nil {
		return bytes.Clone(source)
	}

	return buf.Bytes()
}

func parseSource(source []byte) (map[string]any, error) {
	if len(bytes.TrimSpace(source)) == 0 {
		return nil, badRequest(typeValidation, "Validation Failed: 1: source is missing;")
	}

	v, err := decode(source)

	src, ok := v.(map[string]any)
	if err != nil || !ok {
		e := mapperParsing("failed to parse")

		why := "the document is not a JSON object"
		if err != nil {
			why = err.Error()
		}

		e.Cause = &Error{Type: "json_parse_exception", Reason: why}

		return nil, e
	}

	return src, nil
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
	if d := x.docs[id]; d != nil {
		return d.version + 1
	}

	if t, ok := x.deleted[id]; ok && now.Sub(t.at) < tombstoneTTL {
		return t.version + 1
	}

	return 1
}

func (x *index) conflict(format string, args ...any) *Error {
	return &Error{
		Status: http.StatusConflict, Type: typeVersionConflict, Reason: fmt.Sprintf(format, args...),
		Meta: map[string]any{keyIndex: x.name, keyIndexUUID: x.uuid, keyShard: "0"},
	}
}

func (x *index) checkConditions(id string, o WriteOptions) error {
	d := x.docs[id]

	if o.Create && d != nil {
		return x.conflict("[%s]: version conflict, document already exists (current version [%d])", id, d.version)
	}

	if (o.IfSeqNo == nil) != (o.IfPrimaryTerm == nil) {
		return badRequest(typeValidation, "Validation Failed: 1: ifSeqNo and ifPrimaryTerm must be set together;")
	}

	if o.IfSeqNo == nil {
		return nil
	}

	if d == nil {
		return x.conflict("[%s]: version conflict, required seqNo [%d], primary term [%d]. but no document was found",
			id, *o.IfSeqNo, *o.IfPrimaryTerm)
	}

	if d.seq != *o.IfSeqNo || *o.IfPrimaryTerm != primaryTerm {
		return x.conflict("[%s]: version conflict, required seqNo [%d], primary term [%d]. current document has seqNo [%d] and primary term [%d]",
			id, *o.IfSeqNo, *o.IfPrimaryTerm, d.seq, primaryTerm)
	}

	return nil
}

func (c *Cluster) writeResult(x *index, id string, version, seq int64, result string) *WriteResult {
	return &WriteResult{
		Index: x.name, Type: c.docType(), ID: id, Version: version, Result: result,
		Shards: ShardResult{Total: 1 + x.replicas, Successful: 1 + c.profile.Load().assignedReplicas(x)},
		SeqNo:  seq, PrimaryTerm: primaryTerm,
	}
}

// GetDocument returns a document; Found is false when only the document is
// missing.
func (c *Cluster) GetDocument(name, id string) (*GetResult, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	x := c.indexes[name]
	if x == nil {
		return nil, indexNotFound(name)
	}

	out := &GetResult{Index: name, Type: c.docType(), ID: id}

	if d := x.docs[id]; d != nil {
		version, seq, term := d.version, d.seq, int64(primaryTerm)
		out.Found, out.Version, out.SeqNo, out.PrimaryTerm = true, &version, &seq, &term
		out.Source = bytes.Clone(d.source)
	}

	return out, nil
}

// DeleteDocument deletes a document. Deleting a missing one returns the
// "not_found" result, not an error.
func (c *Cluster) DeleteDocument(name, id string, o WriteOptions) (*WriteResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.deleteDocument(name, id, o)
}

func (c *Cluster) deleteDocument(name, id string, o WriteOptions) (*WriteResult, error) {
	x := c.indexes[name]
	if x == nil {
		return nil, indexNotFound(name)
	}

	if err := x.checkConditions(id, o); err != nil {
		return nil, err
	}

	result := resultNotFound
	if x.docs[id] != nil {
		result = resultDeleted
	}

	version := x.remove(id, c.clock.Now())

	return c.writeResult(x, id, version, x.nextSeq-1, result), nil
}

// remove drops a document, leaving a tombstone, and returns the version of the
// delete.
func (x *index) remove(id string, now time.Time) int64 {
	version := x.nextVersion(id, now)
	x.nextSeq++

	delete(x.docs, id)

	if len(x.deleted) >= maxTombstones {
		for k, t := range x.deleted {
			if now.Sub(t.at) >= tombstoneTTL {
				delete(x.deleted, k)
			}
		}
	}

	x.deleted[id] = tombstone{version: version, at: now}

	return version
}

// updateRequest is the body of a partial update.
type updateRequest struct {
	doc, upsert map[string]any
	docAsUpsert bool
	keepNoop    bool
}

func parseUpdate(body []byte) (*updateRequest, error) {
	req, err := decodeObject(body)
	if err != nil {
		return nil, err
	}

	u := &updateRequest{}

	for k, v := range req {
		obj, isObj := v.(map[string]any)

		switch k {
		case keyDoc, "upsert":
			if !isObj {
				return nil, parsing("[UpdateRequest] field [%s] must be an object", k)
			}

			if k == keyDoc {
				u.doc = obj
			} else {
				u.upsert = obj
			}
		case "doc_as_upsert":
			u.docAsUpsert = scalarString(v) == dynamicTrue
		case "detect_noop":
			u.keepNoop = scalarString(v) == dynamicFalse
		default:
			return nil, Unsupported("[%s] in an update request", k)
		}
	}

	if u.doc == nil {
		return nil, badRequest(typeValidation, "Validation Failed: 1: script or doc is missing;")
	}

	return u, nil
}

// UpdateDocument merges a partial document into a stored one, or stores the
// upsert document when it is missing.
func (c *Cluster) UpdateDocument(name, id string, body []byte, o WriteOptions) (*WriteResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.updateDocument(name, id, body, o)
}

func (c *Cluster) updateDocument(name, id string, body []byte, o WriteOptions) (*WriteResult, error) {
	u, err := parseUpdate(body)
	if err != nil {
		return nil, err
	}

	// An update creates a missing index even when it then finds no document.
	x, err := c.writable(name)
	if err != nil {
		return nil, err
	}

	if x.docs[id] == nil {
		return c.insertUpdate(x, id, u, o)
	}

	if cerr := x.checkConditions(id, o); cerr != nil {
		return nil, cerr
	}

	d := x.docs[id]

	cur, err := decodeObject(d.source)
	if err != nil {
		return nil, err
	}

	next := mergeDocs(cloneMap(cur), u.doc)

	if !u.keepNoop && reflect.DeepEqual(cur, next) {
		res := c.writeResult(x, id, d.version, d.seq, resultNoop)
		res.Shards = ShardResult{}

		return res, nil
	}

	return c.storeObject(name, id, next)
}

// insertUpdate handles an update of a missing document.
func (c *Cluster) insertUpdate(x *index, id string, u *updateRequest, o WriteOptions) (*WriteResult, error) {
	doc := u.upsert
	if u.docAsUpsert {
		doc = u.doc
	}

	if doc != nil && o.IfSeqNo == nil {
		return c.storeObject(x.name, id, doc)
	}

	return nil, &Error{
		Status: http.StatusNotFound, Type: typeDocumentMissing, Reason: "[" + id + "]: document missing",
		Meta: map[string]any{keyIndex: x.name, keyIndexUUID: x.uuid, keyShard: "0"},
	}
}

func (c *Cluster) storeObject(name, id string, doc map[string]any) (*WriteResult, error) {
	source, err := encodeJSON(doc)
	if err != nil {
		return nil, mapperParsing("failed to serialize the document: %s", err)
	}

	return c.indexDocument(name, id, source, WriteOptions{})
}

// mergeDocs merges a partial document: objects recursively, anything else by
// replacement.
func mergeDocs(dst, src map[string]any) map[string]any {
	for k, v := range src {
		sub, ok := v.(map[string]any)
		cur, isObj := dst[k].(map[string]any)

		if ok && isObj {
			dst[k] = mergeDocs(cur, sub)
		} else {
			dst[k] = v
		}
	}

	return dst
}

// ParseSeqNo reads an if_seq_no or if_primary_term value.
func ParseSeqNo(name, s string) (*int64, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return nil, illegal("Failed to parse long parameter [%s] with value [%s]", name, s)
	}

	return &n, nil
}
