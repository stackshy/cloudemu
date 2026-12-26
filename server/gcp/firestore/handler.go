// Package firestore implements the GCP Firestore REST API as a server.Handler.
// Real cloud.google.com/go/firestore clients constructed via NewRESTClient
// hit this handler the same way they hit firestore.googleapis.com.
//
// Supported operations (parity with AWS DynamoDB):
//
//	POST   /v1/projects/{p}/databases/{db}/documents/{collection}        : create document
//	POST   /v1/projects/{p}/databases/{db}/documents/{collection}?documentId={id}
//	GET    /v1/projects/{p}/databases/{db}/documents/{collection}        : list documents
//	GET    /v1/projects/{p}/databases/{db}/documents/{collection}/{id}   : get document
//	PATCH  /v1/projects/{p}/databases/{db}/documents/{collection}/{id}   : update document
//	DELETE /v1/projects/{p}/databases/{db}/documents/{collection}/{id}   : delete document
package firestore

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

// Path-segment values used in Firestore REST URLs.
const (
	segProjects  = "projects"
	segDatabases = "databases"
	segDocuments = "documents"
)

// Static sentinel errors so the err113 lint stays satisfied while keeping
// messages readable.
var (
	errNotDocPath     = errStr("not a firestore document path")
	errInvalidDocName = errStr("invalid document name")
	errMissingDocID   = errStr("missing document id in name")
)

// errStr is a string-backed error type so we can declare sentinel errors
// without pulling in errors.New (which trips the err113 linter).
type errStr string

func (e errStr) Error() string { return string(e) }

const (
	contentTypeJSON = "application/json"
	maxBodyBytes    = 5 << 20
)

// Reserved item keys the handler stores alongside user fields. The document id
// is the driver partition key; createTime/updateTime carry stable commit
// timestamps. None are surfaced as document fields.
//
// Each key is prefixed with a NUL byte so it cannot collide with a real
// Firestore field name (field names are UTF-8 text and never contain NUL).
// This lets a user field literally named "id", or "__createTime__" /
// "__updateTime__", round-trip through storage instead of being clobbered by
// the handler's bookkeeping.
const (
	fieldID         = "\x00id"
	fieldCreateTime = "\x00createTime"
	fieldUpdateTime = "\x00updateTime"
	// fieldCollPath is a transient, never-persisted key set on a cloned item
	// during a collection-group (allDescendants) query so the response can
	// reconstruct each document's owning collection path. Matched documents
	// come from many different subcollections, not the query's base collection.
	fieldCollPath = "\x00collPath"
	// fieldNameKey is a transient key holding a queried document's full name in
	// the form __name__ filters compare against.
	fieldNameKey = "\x00nameKey"
)

// isReservedKey reports whether k is a handler-internal item key that must not
// be emitted as a Firestore document field.
func isReservedKey(k string) bool {
	return k == fieldID || k == fieldCreateTime || k == fieldUpdateTime || k == fieldCollPath || k == fieldNameKey
}

// reference is the Go carrier for a referenceValue.
type reference = firestorevalue.Reference

// Handler serves Firestore REST API requests against a database driver.
type Handler struct {
	db   dbdriver.Database
	txns *transactionRegistry

	// commitMu makes each :commit's read-set conflict check and its write
	// apply a single atomic section. dbdriver.Database (shared with the
	// DynamoDB and CosmosDB backends) has no notion of a document's expected
	// read state, so checkTransactionConflict's h.db.GetItem calls and
	// applyStaged's h.db.TransactWriteItems call are otherwise two separate,
	// unsynchronized store operations: two concurrent commits on the same
	// document could each pass the conflict check before either applies,
	// then both overwrite -- a lost update. Serializing the whole commit body
	// behind this lock closes that window. It is always the OUTERMOST lock
	// taken here -- acquired before any h.db call and held for the duration
	// of one commit, while the store's own locking is acquired and released
	// within each individual h.db call and never held across them -- so
	// nesting is one-directional and this can never deadlock against it.
	// Only :commit takes it; other handler reads (GetItem, batchGet,
	// runQuery, ...) are unaffected.
	commitMu sync.Mutex

	clock      config.Clock
	timeMu     sync.Mutex
	lastCommit time.Time
}

// Option configures a Handler.
type Option func(*Handler)

// WithClock sets the clock that stamps commit, read and transaction times.
func WithClock(c config.Clock) Option {
	return func(h *Handler) {
		if c != nil {
			h.clock = c
		}
	}
}

// New returns a Firestore handler backed by db.
func New(db dbdriver.Database, opts ...Option) *Handler {
	h := &Handler{db: db, clock: config.RealClock{}}
	for _, o := range opts {
		o(h)
	}

	h.txns = newTransactionRegistry(h.clock)

	return h
}

// serviceLabel is the googleapis host label of the API.
const serviceLabel = "firestore"

// databasesTemplate is the path template of a project's databases.
const databasesTemplate = "/v1/projects/{project}/" + segDatabases

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims returns true for /v1/projects/.../databases/.../documents paths.
func (*Handler) claims(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/v1/projects/")
}

// Routes declares the data plane, which lives below a database.
func (h *Handler) Routes() []server.Route {
	return sharedpath.Routes(serviceLabel, h.claims,
		databasesTemplate+"/**",
	)
}

// ServeHTTP routes the request based on URL path shape.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.checkDatabase(w, r.URL.Path) {
		return
	}

	// Batched write API: POST .../documents:commit, .../documents:batchGet,
	// .../documents:runQuery. These end with `:action`.
	if action, base, ok := splitActionSuffix(r.URL.Path); ok {
		h.serveAction(w, r, base, action)
		return
	}

	parts, err := parseFirestorePath(r.URL.Path)
	if err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
		return
	}

	if parts.documentID == "" {
		// Collection-level operation.
		switch r.Method {
		case http.MethodPost:
			h.createDocument(w, r, parts)
		case http.MethodGet:
			h.listDocuments(w, r, parts)
		default:
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		}

		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getDocument(w, r, parts)
	case http.MethodPatch:
		h.updateDocument(w, r, parts)
	case http.MethodDelete:
		h.deleteDocument(w, r, parts)
	default:
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
	}
}

// splitActionSuffix detects URLs of the form "{base}:{action}" and returns
// the action name and base path. Example: "/v1/.../documents:commit" →
// ("commit", "/v1/.../documents", true).
func splitActionSuffix(path string) (action, base string, ok bool) {
	colonIdx := strings.LastIndex(path, ":")
	if colonIdx < 0 {
		return "", "", false
	}

	// Must be after the last "/" to be a method action; otherwise it's part
	// of the path (rare, but be safe).
	slashIdx := strings.LastIndex(path, "/")
	if colonIdx < slashIdx {
		return "", "", false
	}

	return path[colonIdx+1:], path[:colonIdx], true
}

// serveAction handles the batch write/read endpoints used by Firestore's
// REST API. Real Firestore's gRPC API uses individual RPCs; the REST API
// bundles them under :commit / :batchGet / :runQuery / :runAggregationQuery.
func (h *Handler) serveAction(w http.ResponseWriter, r *http.Request, base, action string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	switch action {
	case "commit":
		h.commit(w, r, base)
	case "batchWrite":
		h.batchWrite(w, r, base)
	case "partitionQuery":
		h.partitionQuery(w, r, base)
	case "batchGet":
		h.batchGet(w, r, base)
	case "runQuery":
		h.runQuery(w, r, base)
	case "runAggregationQuery":
		h.runAggregationQuery(w, r, base)
	case "beginTransaction":
		h.beginTransaction(w, base)
	case "rollback":
		h.rollback(w, r)
	case "listCollectionIds":
		h.listCollectionIDs(w, r, base)
	default:
		writeError(w, http.StatusNotImplemented, "UNIMPLEMENTED", "action not implemented: "+action)
	}
}

// fieldTransform mirrors google.firestore.v1.DocumentTransform.FieldTransform:
// a field path plus exactly one transform kind. The SDK sends these in
// Write.updateTransforms, applied atomically after the update against the
// document's current server value.
type fieldTransform struct {
	FieldPath             string      `json:"fieldPath"`
	SetToServerValue      serverValue `json:"setToServerValue,omitempty"` // "REQUEST_TIME"
	Increment             *value      `json:"increment,omitempty"`
	Maximum               *value      `json:"maximum,omitempty"`
	Minimum               *value      `json:"minimum,omitempty"`
	AppendMissingElements *arrayValue `json:"appendMissingElements,omitempty"`
	RemoveAllFromArray    *arrayValue `json:"removeAllFromArray,omitempty"`
}

// serverValue decodes a DocumentTransform.FieldTransform.ServerValue sent as
// its enum name ("REQUEST_TIME") or its protobuf number (REQUEST_TIME=1), as
// the REST client does.
type serverValue string

//nolint:gochecknoglobals // static lookup table
var serverValueNames = map[int]serverValue{1: serverValueRequestTime}

func (s *serverValue) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}

		*s = serverValue(v)

		return nil
	}

	var n int
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}

	*s = serverValueNames[n] // unknown numbers stay "" and are ignored downstream

	return nil
}

// precondition mirrors google.firestore.v1.Precondition: an exists check or an
// optimistic-concurrency updateTime match.
type precondition struct {
	Exists     *bool   `json:"exists,omitempty"`
	UpdateTime *string `json:"updateTime,omitempty"`
}

// checkTransactionConflict enforces optimistic concurrency for a transactional
// commit: every document the transaction read (via batchGet, while it was
// open) must still be in the exact state it was read in (same existence, same
// stored commit time), or the commit is aborted with HTTP 409/ABORTED so the
// SDK's RunTransaction retries the whole attempt against fresh data. Without
// this, concurrent read-modify-write transactions (two clients both
// incrementing a counter) would silently race and lose updates instead of one
// being serialized after the other, since applyStaged otherwise persists every
// commit's writes unconditionally. An empty reads (no transaction, or one that
// read nothing) is always conflict-free.
func (h *Handler) checkTransactionConflict(w http.ResponseWriter, r *http.Request, reads map[string]txnRead) bool {
	for docName, snap := range reads {
		p, id, perr := splitDocumentName(docName)
		if perr != nil {
			continue
		}

		item, gerr := h.db.GetItem(r.Context(), p.tableKey(), map[string]any{fieldID: id})

		switch {
		case gerr != nil && !cerrors.IsNotFound(gerr):
			writeErr(w, gerr)
			return false
		case gerr != nil:
			if snap.existed {
				return abortTransaction(w, docName)
			}
		case !snap.existed || !existingUpdateTime(item).Equal(snap.updateTime):
			return abortTransaction(w, docName)
		}
	}

	return true
}

// abortTransaction writes the ABORTED response for a transaction commit whose
// read-set no longer matches the current document state. HTTP 409 is
// deliberate: the REST client library maps it to gRPC codes.Aborted (the exact
// code RunTransaction checks) regardless of the JSON body's status string.
func abortTransaction(w http.ResponseWriter, docName string) bool {
	writeError(w, http.StatusConflict, "ABORTED",
		"transaction aborted: document changed since it was read in this transaction: "+docName)

	return false
}

// trackStaged records sw in the overlay under its document key, appending the
// key to order the first time it is seen so a later write to the same document
// replaces the earlier one while preserving apply order.
func trackStaged(order []string, overlay map[string]*stagedWrite, sw *stagedWrite) []string {
	k := stageKey(sw.table, sw.id)
	if _, seen := overlay[k]; !seen {
		order = append(order, k)
	}

	overlay[k] = sw

	return order
}

// stagedExisting resolves the current document state for a (table, id) as seen
// within the batch: an earlier staged write in the overlay takes precedence
// over the persisted store. A missing document (or collection) reports exists
// false without error.
func (h *Handler) stagedExisting(
	ctx context.Context, overlay map[string]*stagedWrite, table, id string,
) (item map[string]any, exists bool, err error) {
	if sw, ok := overlay[stageKey(table, id)]; ok {
		if sw.isDelete {
			return nil, false, nil
		}

		return sw.item, true, nil
	}

	existing, gerr := h.db.GetItem(ctx, table, map[string]any{fieldID: id})
	if gerr != nil {
		if cerrors.IsNotFound(gerr) {
			return nil, false, nil
		}

		return nil, false, gerr
	}

	return existing, true, nil
}

// applyStaged persists the staged writes, grouped by collection so each
// collection's puts and deletes land through the atomic TransactWriteItems.
// Preconditions were already checked against the snapshot in phase 1, so the
// apply cannot fail on a precondition.
func (h *Handler) applyStaged(ctx context.Context, order []string, overlay map[string]*stagedWrite) error {
	putsByTable := map[string][]map[string]any{}
	delsByTable := map[string][]map[string]any{}

	var tables []string

	seen := map[string]bool{}

	for _, k := range order {
		sw := overlay[k]
		if !seen[sw.table] {
			seen[sw.table] = true

			tables = append(tables, sw.table)
		}

		if sw.isDelete {
			delsByTable[sw.table] = append(delsByTable[sw.table], map[string]any{fieldID: sw.id})
		} else {
			putsByTable[sw.table] = append(putsByTable[sw.table], sw.item)
		}
	}

	for _, table := range tables {
		h.ensureCollection(ctx, table)

		if err := h.db.TransactWriteItems(ctx, table, putsByTable[table], delsByTable[table]); err != nil {
			return err
		}
	}

	return nil
}

// mergeUpdateBase produces the item to write before transforms are applied.
// A masked write merges the masked paths onto the stored document. A
// transform-carrying write with no field writes also merges (clones the stored
// document) so the transforms layer onto the existing fields rather than
// replacing them. A plain Set (no mask, no transforms) replaces wholesale.
func mergeUpdateBase(existing, body map[string]any, id string, op *writeOp) map[string]any {
	switch {
	case op.UpdateMask != nil:
		return mergeMasked(existing, body, id, op.UpdateMask.FieldPaths)
	case len(op.UpdateTransforms) > 0 && len(op.Update.Fields) == 0:
		return mergeMasked(existing, body, id, nil)
	default:
		return body
	}
}

// existingUpdateTime reads the stored commit timestamp of a document, returning
// the zero time when the item is absent or has none (written through the Go
// API).
func existingUpdateTime(item map[string]any) time.Time {
	if t, ok := item[fieldUpdateTime].(time.Time); ok {
		return t
	}

	return time.Time{}
}

// checkPrecondition enforces a currentDocument precondition. An exists check
// gates presence; an updateTime check enforces optimistic concurrency (the
// stored commit time must match exactly).
func checkPrecondition(pc *precondition, exists bool, updateTime time.Time, name string) *apiError {
	if pc == nil {
		return nil
	}

	if pc.Exists != nil && !*pc.Exists && exists {
		return &apiError{http.StatusConflict, statusAlreadyExists, "document already exists: " + name}
	}

	if pc.Exists != nil && *pc.Exists && !exists {
		return &apiError{http.StatusNotFound, statusNotFound, "no document to update: " + name}
	}

	return checkUpdateTimePrecondition(pc, exists, updateTime, name)
}

// checkUpdateTimePrecondition enforces currentDocument.updateTime: the stored
// commit time must exist and match exactly (optimistic concurrency).
func checkUpdateTimePrecondition(pc *precondition, exists bool, updateTime time.Time, name string) *apiError {
	if pc.UpdateTime == nil {
		return nil
	}

	want, perr := time.Parse(time.RFC3339Nano, *pc.UpdateTime)
	if perr != nil {
		return invalidArgument("invalid updateTime precondition: " + *pc.UpdateTime)
	}

	if !exists || !updateTime.Equal(want) {
		return &apiError{http.StatusBadRequest, statusFailedPrecondition, "document update time mismatch: " + name}
	}

	return nil
}

// mergeMasked builds the merged item for a masked update: it starts from the
// stored document (preserving unmasked fields and the reserved keys), then for
// each masked path writes the new value or deletes it when absent from body.
//
// A dotted field path (e.g. "profile.age") addresses a NESTED field: the path
// is split into segments, intermediate maps are descended (created as needed),
// and the leaf is set or deleted. This matches real Firestore's updateMask
// semantics: a masked nested path present in the body is written, and a masked
// nested path absent from the body deletes just that nested leaf while sibling
// fields are left untouched.
func mergeMasked(existing, body map[string]any, id string, paths []string) map[string]any {
	merged := map[string]any{fieldID: id}
	for k, v := range existing {
		merged[k] = v
	}

	for _, path := range paths {
		segs := splitFieldPath(path)
		if v, ok := getNestedPath(body, segs); ok {
			setNestedPath(merged, segs, v)
		} else {
			deleteNestedPath(merged, segs)
		}
	}

	return merged
}

// splitFieldPath splits a Firestore field-path string on its unescaped '.'
// separators. A segment wrapped in backticks may contain '.' literally; the
// backticks are stripped. Examples: "a.b" → ["a","b"]; "`a.b`.c" → ["a.b","c"].
// (Backslash-escaped backticks inside a quoted segment are not handled; the
// common unescaped and backtick-quoted cases are.)
func splitFieldPath(path string) []string {
	var (
		segs   []string
		b      strings.Builder
		inTick bool
	)

	for _, r := range path {
		switch {
		case r == '`':
			inTick = !inTick
		case r == '.' && !inTick:
			segs = append(segs, b.String())
			b.Reset()
		default:
			b.WriteRune(r)
		}
	}

	return append(segs, b.String())
}

// getNestedPath returns the value at segs within m (descending nested maps),
// reporting whether the full path was present.
func getNestedPath(m map[string]any, segs []string) (any, bool) {
	var cur any = m

	for _, s := range segs {
		cm, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}

		v, ok := cm[s]
		if !ok {
			return nil, false
		}

		cur = v
	}

	return cur, true
}

// setNestedPath sets val at the segmented path within m, cloning maps along the
// descent so the stored (shared) document is never mutated in place. Missing or
// non-map intermediate values are replaced by a fresh map, matching Firestore's
// behavior of overwriting a scalar when a nested path is written through it.
func setNestedPath(m map[string]any, segs []string, val any) {
	if len(segs) == 1 {
		m[segs[0]] = val
		return
	}

	child := cloneStringMap(m[segs[0]])
	m[segs[0]] = child
	setNestedPath(child, segs[1:], val)
}

// deleteNestedPath removes the leaf at the segmented path within m, cloning
// maps along the descent so the stored document is not mutated in place. A path
// whose intermediates are absent is a no-op.
func deleteNestedPath(m map[string]any, segs []string) {
	if len(segs) == 1 {
		delete(m, segs[0])
		return
	}

	existing, ok := m[segs[0]].(map[string]any)
	if !ok {
		return
	}

	child := cloneStringMap(existing)
	m[segs[0]] = child
	deleteNestedPath(child, segs[1:])
}

// cloneStringMap returns a shallow copy of v when it is a map[string]any, or a
// fresh empty map otherwise. Cloning the immediate level is enough: descent
// re-clones each deeper level it walks into, so a stored map is never aliased
// and mutated.
func cloneStringMap(v any) map[string]any {
	src, ok := v.(map[string]any)
	if !ok {
		return map[string]any{}
	}

	dst := make(map[string]any, len(src))
	for k, val := range src {
		dst[k] = val
	}

	return dst
}

// batchGet handles POST .../documents:batchGet, the batched-read endpoint.
// The Go SDK's DocumentRef.Get / Transaction.Get both route through this
// endpoint (never the single-document GET verb), so it (not getDocument) is
// the read path that must feed the transaction registry.
type batchGetRequest struct {
	Documents   []string `json:"documents"`
	Transaction string   `json:"transaction,omitempty"`
	Mask        *struct {
		FieldPaths []string `json:"fieldPaths"`
	} `json:"mask,omitempty"`
}

type batchGetResponseEntry struct {
	Found    *document `json:"found,omitempty"`
	Missing  string    `json:"missing,omitempty"`
	ReadTime string    `json:"readTime"`
}

func (h *Handler) batchGet(w http.ResponseWriter, r *http.Request, base string) {
	var req batchGetRequest

	if !decodeJSON(w, r, &req) {
		return
	}

	scope := requestScope(base)
	if aerr := checkNames(scope, req.Documents...); aerr != nil {
		aerr.write(w)
		return
	}

	if req.Transaction != "" && !h.txns.open(req.Transaction, scope.namespacePrefix()) {
		errUnknownTransaction().write(w)
		return
	}

	now := h.readTime()

	// REST batchGet returns ONE JSON array containing an entry per requested
	// document; emitting separate arrays would truncate the client's decode
	// to the first entry.
	entries := make([]batchGetResponseEntry, 0, len(req.Documents))

	for _, docName := range req.Documents {
		p, id, _ := splitDocumentName(docName) // validated by checkNames

		item, gerr := h.db.GetItem(r.Context(), p.tableKey(), map[string]any{fieldID: id})
		if gerr != nil {
			h.txns.recordRead(req.Transaction, docName, false, time.Time{})
			entries = append(entries, batchGetResponseEntry{Missing: docName, ReadTime: now})

			continue
		}

		h.txns.recordRead(req.Transaction, docName, true, existingUpdateTime(item))

		doc := mapToDocument(item, p, id)
		if req.Mask != nil {
			applyFieldMask(&doc, req.Mask.FieldPaths)
		}

		entries = append(entries, batchGetResponseEntry{Found: &doc, ReadTime: now})
	}

	writeJSON(w, http.StatusOK, entries)
}

// runQuery handles POST .../documents:runQuery, for collection scans.
// allResults asks the driver for the entire matched set (runQuery streams
// rather than pages; the driver's zero-limit default is 100).
const allResults = 1 << 30

type runQueryRequest struct {
	StructuredQuery structuredQuery `json:"structuredQuery"`
}

type structuredQuery struct {
	From []struct {
		CollectionID   string `json:"collectionId"`
		AllDescendants bool   `json:"allDescendants"`
	} `json:"from"`
	Where   *queryFilter    `json:"where"`
	OrderBy []orderByClause `json:"orderBy"`
	Limit   int             `json:"limit"`
	Offset  int             `json:"offset"`
	StartAt *queryCursor    `json:"startAt"`
	EndAt   *queryCursor    `json:"endAt"`
	Select  *selectClause   `json:"select"`
}

type orderByClause struct {
	Field     fieldRef  `json:"field"`
	Direction direction `json:"direction"` // ASCENDING (default) or DESCENDING
}

// direction decodes an ORDER BY direction sent as its enum name ("DESCENDING")
// or its protobuf number (ASCENDING=1, DESCENDING=2).
type direction string

//nolint:gochecknoglobals // static lookup table
var directionNames = map[int]direction{1: "ASCENDING", 2: "DESCENDING"}

func (d *direction) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*d = direction(v)
		return nil
	}

	var n int
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*d = directionNames[n]
	return nil
}

// queryCursor is a startAt/endAt boundary: values align positionally to the
// orderBy fields, and before selects the inclusive/exclusive side.
type queryCursor struct {
	Values []value `json:"values"`
	Before bool    `json:"before"`
}

type selectClause struct {
	Fields []fieldRef `json:"fields"`
}

// queryFilter mirrors StructuredQuery.Filter: a single fieldFilter, a
// compositeFilter (AND/OR) of nested filters, or a unaryFilter.
type queryFilter struct {
	FieldFilter     *fieldFilter     `json:"fieldFilter"`
	CompositeFilter *compositeFilter `json:"compositeFilter"`
	UnaryFilter     *unaryFilter     `json:"unaryFilter"`
}

type fieldRef struct {
	FieldPath string `json:"fieldPath"`
}

type fieldFilter struct {
	Field fieldRef `json:"field"`
	Op    fieldOp  `json:"op"`
	Value value    `json:"value"`
}

type compositeFilter struct {
	Op      compositeOp   `json:"op"`
	Filters []queryFilter `json:"filters"`
}

type unaryFilter struct {
	Op    unaryOp  `json:"op"`
	Field fieldRef `json:"field"`
}

// fieldOp decodes a FieldFilter operator sent either as its enum name
// ("EQUAL") or its protobuf number (5), as the REST client does.
type fieldOp string

//nolint:gochecknoglobals // static lookup table
var fieldOpNames = map[int]fieldOp{
	1:  "LESS_THAN",
	2:  "LESS_THAN_OR_EQUAL",
	3:  "GREATER_THAN",
	4:  "GREATER_THAN_OR_EQUAL",
	5:  "EQUAL",
	6:  "NOT_EQUAL",
	7:  "ARRAY_CONTAINS",
	8:  "IN",
	9:  "ARRAY_CONTAINS_ANY",
	10: "NOT_IN",
}

func (o *fieldOp) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*o = fieldOp(v)
		return nil
	}

	var n int
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*o = fieldOpNames[n] // unknown numbers stay "" and fail downstream
	return nil
}

// compositeOp decodes a CompositeFilter operator name or number (AND=1, OR=2).
type compositeOp string

const (
	compositeAnd compositeOp = "AND"
	compositeOr  compositeOp = "OR"
)

//nolint:gochecknoglobals // static lookup table
var compositeOpNames = map[int]compositeOp{1: compositeAnd, 2: compositeOr}

func (o *compositeOp) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*o = compositeOp(v)
		return nil
	}

	var n int
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*o = compositeOpNames[n] // unknown numbers stay "" and fail downstream
	return nil
}

// unaryOp decodes a UnaryFilter operator name or number (IS_NAN=2, IS_NULL=3,
// IS_NOT_NAN=4, IS_NOT_NULL=5).
type unaryOp string

//nolint:gochecknoglobals // static lookup table
var unaryOpNames = map[int]unaryOp{2: "IS_NAN", 3: "IS_NULL", 4: "IS_NOT_NAN", 5: "IS_NOT_NULL"}

func (o *unaryOp) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*o = unaryOp(v)
		return nil
	}

	var n int
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*o = unaryOpNames[n]
	return nil
}

type runQueryResponseEntry struct {
	Document *document `json:"document,omitempty"`
	ReadTime string    `json:"readTime"`
}

func (h *Handler) runQuery(w http.ResponseWriter, r *http.Request, base string) {
	var req runQueryRequest

	if !decodeJSON(w, r, &req) {
		return
	}

	if len(req.StructuredQuery.From) == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "from clause required")
		return
	}

	// runQuery's base path is the PARENT resource (the documents root or a
	// specific document). The queried collection lives directly under it, so
	// the driver table is the parent path joined with the from collection id.
	// This scopes a subcollection query to its own namespace instead of the
	// trailing collection id alone.
	p, perr := parseFirestorePath(base)
	if perr != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", perr.Error())
		return
	}

	from := req.StructuredQuery.From[0]

	if aerr := validateQuery(&req.StructuredQuery); aerr != nil {
		aerr.write(w)
		return
	}

	if aerr := validateNameRefs(&req.StructuredQuery, p); aerr != nil {
		aerr.write(w)
		return
	}

	node, ferr := buildFilterNode(req.StructuredQuery.Where)
	if ferr != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", cerrors.Message(ferr))
		return
	}

	// A collection-group query (allDescendants) matches every collection with the
	// given id at any depth beneath the request's parent, not just the single
	// collection directly under it, so it scans across driver tables.
	if from.AllDescendants {
		h.runGroupQuery(w, r, p, from.CollectionID, node, &req.StructuredQuery)
		return
	}

	p.collection = joinPath(p.parentPath(), from.CollectionID)
	p.documentID = ""

	// Fetch the full collection and evaluate the where clause here with full
	// grammar fidelity (type-aware, AND/OR/NOT, IN/array-contains, unary). A
	// never-written collection has no driver table; real Firestore returns an
	// empty result set rather than an error, so treat NotFound as empty.
	result, err := h.db.Scan(r.Context(), dbdriver.ScanInput{Table: p.tableKey(), Limit: allResults})
	if err != nil {
		if cerrors.IsNotFound(err) {
			streamQueryResults(w, nil, p, h.readTime())
			return
		}

		writeErr(w, err)
		return
	}

	matched, merr := filterDocuments(tagItems(result.Items, p.collection), node)
	if merr != nil {
		writeErr(w, merr)
		return
	}

	// Shape the matched set: order by, cursors, offset/limit, then select.
	matched = shapeResults(matched, &req.StructuredQuery)

	streamQueryResults(w, matched, p, h.readTime())
}

// runGroupQuery serves a collection-group runQuery (from.allDescendants=true).
// It scans every collection in the request's (project, database) namespace whose
// final path segment equals collectionID and that is a descendant of the request
// base, tags each matched document with its owning collection path, then filters,
// shapes, and streams the combined set. base carries the project/database and the
// parent path the group is scoped under (empty at the documents root).
func (h *Handler) runGroupQuery(
	w http.ResponseWriter, r *http.Request, base firestorePath,
	collectionID string, node expr.Node, q *structuredQuery,
) {
	items, err := h.scanCollectionGroup(r.Context(), base, collectionID)
	if err != nil {
		writeErr(w, err)
		return
	}

	matched, merr := filterDocuments(items, node)
	if merr != nil {
		writeErr(w, merr)
		return
	}

	matched = shapeResults(matched, q)

	streamGroupResults(w, matched, base.project, base.database, h.readTime())
}

// scanCollectionItems returns every document in a single collection table. A
// never-written collection has no driver table; real Firestore treats that as an
// empty result set rather than an error, so NotFound maps to no items.
func (h *Handler) scanCollectionItems(ctx context.Context, table string) ([]map[string]any, error) {
	result, err := h.db.Scan(ctx, dbdriver.ScanInput{Table: table, Limit: allResults})
	if err != nil {
		if cerrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, err
	}

	return result.Items, nil
}

// scanCollectionGroup gathers every document belonging to a collection whose id
// (final path segment) equals collectionID and that is a descendant of base,
// within base's (project, database) namespace. Each returned item is a clone
// tagged with fieldCollPath (its owning collection path) so callers can rebuild
// the document's resource name. A never-written collection is skipped.
func (h *Handler) scanCollectionGroup(
	ctx context.Context, base firestorePath, collectionID string,
) ([]map[string]any, error) {
	tables, err := h.db.ListTables(ctx)
	if err != nil {
		return nil, err
	}

	nsPrefix := base.namespacePrefix()
	parent := base.parentPath()

	var items []map[string]any

	for _, t := range tables {
		if !strings.HasPrefix(t, nsPrefix) {
			continue
		}

		coll := t[len(nsPrefix):]
		if lastPathSegment(coll) != collectionID {
			continue
		}

		if parent != "" && !strings.HasPrefix(coll, parent+"/") {
			continue
		}

		res, serr := h.db.Scan(ctx, dbdriver.ScanInput{Table: t, Limit: allResults})
		if serr != nil {
			if cerrors.IsNotFound(serr) {
				continue
			}

			return nil, serr
		}

		items = append(items, tagItems(res.Items, coll)...)
	}

	return items, nil
}

// lastPathSegment returns the final "/"-separated segment of a collection path,
// i.e. its collection id ("cities/SF/landmarks" → "landmarks").
func lastPathSegment(path string) string {
	if i := strings.LastIndex(path, "/"); i >= 0 {
		return path[i+1:]
	}

	return path
}

// tagItems clones queried documents, recording the collection each belongs to.
func tagItems(items []map[string]any, coll string) []map[string]any {
	out := make([]map[string]any, len(items))

	for i, it := range items {
		tagged := maps.Clone(it)
		tagged[fieldCollPath] = coll
		id, _ := it[fieldID].(string)
		tagged[fieldNameKey] = nameKey(joinPath(coll, id))
		out[i] = tagged
	}

	return out
}

// filterDocuments keeps the items matching node (a nil node matches all).
func filterDocuments(items []map[string]any, node expr.Node) ([]map[string]any, error) {
	out := make([]map[string]any, 0, len(items))

	for _, item := range items {
		if node == nil {
			out = append(out, item)
			continue
		}

		ok, err := expr.Eval(node, item)
		if err != nil {
			return nil, err
		}

		if ok {
			out = append(out, item)
		}
	}

	return out, nil
}

func streamQueryResults(w http.ResponseWriter, items []map[string]any, p firestorePath, now string) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("[")) //nolint:errcheck // best-effort streaming response

	for i, item := range items {
		if i > 0 {
			w.Write([]byte(",")) //nolint:errcheck // best-effort
		}

		id, _ := item[fieldID].(string)
		doc := mapToDocument(item, p, id)

		_ = json.NewEncoder(w).Encode(runQueryResponseEntry{Document: &doc, ReadTime: now})
	}

	w.Write([]byte("]")) //nolint:errcheck // best-effort
}

// streamGroupResults streams collection-group query results. Each item was
// tagged (in runGroupQuery) with fieldCollPath (its owning collection path)
// so every document's resource name is rebuilt from its own subcollection
// rather than a single shared collection.
func streamGroupResults(w http.ResponseWriter, items []map[string]any, project, database, now string) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("[")) //nolint:errcheck // best-effort streaming response

	for i, item := range items {
		if i > 0 {
			w.Write([]byte(",")) //nolint:errcheck // best-effort
		}

		coll, _ := item[fieldCollPath].(string)
		id, _ := item[fieldID].(string)
		p := firestorePath{project: project, database: database, collection: coll}
		doc := mapToDocument(item, p, id)

		_ = json.NewEncoder(w).Encode(runQueryResponseEntry{Document: &doc, ReadTime: now})
	}

	w.Write([]byte("]")) //nolint:errcheck // best-effort
}

// splitDocumentName parses a fully-qualified document resource name
// "projects/{p}/databases/{db}/documents/{coll...}/{id}" into a firestorePath
// (whose collection is the full parent path, so subcollections keep their own
// namespace) plus the document id. The segments after "documents" must form a
// complete collection/document sequence (an even count ending at a document).
func splitDocumentName(name string) (firestorePath, string, error) {
	parts := strings.Split(name, "/")

	const (
		minParts                = 6
		idxProject, idxDatabase = 1, 3
		idxFirstSeg             = 5
	)

	if len(parts) < minParts ||
		parts[0] != segProjects ||
		parts[2] != segDatabases ||
		parts[4] != segDocuments {
		return firestorePath{}, "", fmt.Errorf("%w: %s", errInvalidDocName, name)
	}

	segs := trimEmpty(parts[idxFirstSeg:])
	if len(segs) == 0 || len(segs)%2 != 0 {
		return firestorePath{}, "", fmt.Errorf("%w: %s", errMissingDocID, name)
	}

	p := firestorePath{
		project:    parts[idxProject],
		database:   parts[idxDatabase],
		collection: strings.Join(segs[:len(segs)-1], "/"),
	}

	return p, segs[len(segs)-1], nil
}

// firestorePath holds the components extracted from a Firestore URL.
type firestorePath struct {
	project    string
	database   string
	collection string
	documentID string
}

// parentPath returns the resource path this location represents relative to the
// documents root: the collection path, extended with the document id when the
// path addresses a specific document. It is the prefix a child collection is
// nested under.
func (p firestorePath) parentPath() string {
	return joinPath(p.collection, p.documentID)
}

// nsSep separates the project and database namespace components from the
// collection path inside a driver table key. A NUL byte can never appear in a
// Firestore project id, database id, or collection path (all UTF-8 text without
// NUL), so it cannot collide with any real path content.
const nsSep = "\x00"

// namespacePrefix is the driver-table-key prefix that scopes a collection to a
// single (project, database). Documents under different projects, or under the
// same project but different databases, including the default database
// "(default)" vs a named database, resolve to distinct prefixes and therefore
// never share a collection namespace.
func (p firestorePath) namespacePrefix() string {
	return p.project + nsSep + p.database + nsSep
}

// tableKey returns the driver "table" this location's collection maps to,
// namespaced by project and database. Every driver read/write/list/query/delete
// must key on this, not on the bare collection path, so a document written
// under project A / database X is invisible under project B or database Y.
func (p firestorePath) tableKey() string {
	return p.namespacePrefix() + p.collection
}

// documentName returns this location's full Firestore document resource
// path, for use in a client-facing error message, never the internal,
// NUL-joined driver table key returned by tableKey.
func (p firestorePath) documentName() string {
	return fmt.Sprintf("projects/%s/databases/%s/documents/%s/%s", p.project, p.database, p.collection, p.documentID)
}

// joinPath joins two path segments with "/", tolerating either being empty.
func joinPath(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	default:
		return a + "/" + b
	}
}

// parseFirestorePath extracts the project, database, collection path, and
// optional document id from a Firestore REST path. Everything after
// "documents" is an alternating collection/document sequence, so a
// subcollection is modeled as part of the collection key:
//
//	.../documents                              → collection "",             doc ""
//	.../documents/cities                       → collection "cities",       doc ""
//	.../documents/cities/SF                     → collection "cities",       doc "SF"
//	.../documents/cities/SF/landmarks           → collection "cities/SF/landmarks", doc ""
//	.../documents/cities/SF/landmarks/gg        → collection "cities/SF/landmarks", doc "gg"
//
// The full parent path becomes the driver "table", so a subcollection lives in
// its own namespace and never contaminates the parent collection.
func parseFirestorePath(path string) (firestorePath, error) {
	rest := strings.TrimPrefix(path, "/v1/")

	parts := strings.Split(rest, "/")

	const (
		minParts    = 5 // projects/{p}/databases/{db}/documents
		idxProject  = 1
		idxDatabase = 3
		idxFirstSeg = 5 // first collection segment
	)

	if len(parts) < minParts ||
		parts[0] != segProjects ||
		parts[2] != segDatabases ||
		parts[4] != segDocuments {
		return firestorePath{}, errNotDocPath
	}

	out := firestorePath{
		project:  parts[idxProject],
		database: parts[idxDatabase],
	}

	segs := trimEmpty(parts[idxFirstSeg:])
	out.collection, out.documentID = splitCollectionSegments(segs)

	return out, nil
}

// splitCollectionSegments splits the alternating collection/document segments
// after "documents" into the collection (parent) path and, when the path ends
// at a document, its id. An odd count ends at a collection (no doc id); an even
// count ends at a document whose id is the last segment.
func splitCollectionSegments(segs []string) (collection, documentID string) {
	if len(segs) == 0 {
		return "", ""
	}

	if len(segs)%2 == 1 {
		return strings.Join(segs, "/"), ""
	}

	return strings.Join(segs[:len(segs)-1], "/"), segs[len(segs)-1]
}

// trimEmpty drops a trailing empty segment produced by a trailing slash.
func trimEmpty(segs []string) []string {
	for len(segs) > 0 && segs[len(segs)-1] == "" {
		segs = segs[:len(segs)-1]
	}

	return segs
}

func (h *Handler) createDocument(w http.ResponseWriter, r *http.Request, p firestorePath) {
	docID := r.URL.Query().Get("documentId")

	explicitID := docID != ""
	if !explicitID {
		docID = autoID()
	}

	if aerr := validateDocumentPath(p.collection, docID); aerr != nil {
		aerr.write(w)
		return
	}

	var inDoc document

	if !decodeJSON(w, r, &inDoc) {
		return
	}

	// CreateDocument with an explicit id must fail if that id already exists,
	// rather than silently overwriting (real Firestore returns ALREADY_EXISTS).
	if explicitID {
		if _, err := h.db.GetItem(r.Context(), p.tableKey(), map[string]any{fieldID: docID}); err == nil {
			writeError(w, http.StatusConflict, "ALREADY_EXISTS",
				"document "+docID+" already exists")

			return
		}
	}

	item := fieldsToMap(inDoc.Fields)
	item[fieldID] = docID
	stampTimes(item, nil, h.commitTime())

	// Firestore creates a collection lazily on first write; the driver requires
	// the "table" to exist, so ensure it before writing.
	h.ensureCollection(r.Context(), p.tableKey())

	if err := h.db.PutItem(r.Context(), p.tableKey(), item); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, mapToDocument(item, p, docID))
}

// ensureCollection lazily creates a Firestore collection (driver table keyed on
// the reserved document-id field) so a first write doesn't fail with "collection
// not found". table is the namespaced driver key (project + database +
// collection). An already-exists result is benign.
func (h *Handler) ensureCollection(ctx context.Context, table string) {
	_ = h.db.CreateTable(ctx, dbdriver.TableConfig{Name: table, PartitionKey: fieldID})
}

func (h *Handler) getDocument(w http.ResponseWriter, r *http.Request, p firestorePath) {
	item, err := h.db.GetItem(r.Context(), p.tableKey(), map[string]any{fieldID: p.documentID})
	if err != nil {
		// A never-written collection reports NotFound with a message built from
		// the internal driver table key (project+database+collection, NUL-joined);
		// craft a clean, path-based message instead of leaking it onto the wire.
		if cerrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", p.documentName()+" not found")
			return
		}

		writeErr(w, err)

		return
	}

	doc := mapToDocument(item, p, p.documentID)
	applyFieldMask(&doc, r.URL.Query()["mask.fieldPaths"])
	writeJSON(w, http.StatusOK, doc)
}

// listDocuments handles GET .../{collection}, the ListDocuments RPC. It honors
// pageSize/pageToken (so a large collection pages fully instead of silently
// truncating at the driver's default limit), the optional orderBy, and
// mask.fieldPaths field projection.
func (h *Handler) listDocuments(w http.ResponseWriter, r *http.Request, p firestorePath) {
	q := r.URL.Query()

	page, err := h.documentsPage(r.Context(), p.tableKey(), q.Get("orderBy"), q.Get("pageToken"), atoiOr(q.Get("pageSize"), 0))
	if err != nil {
		// A never-written (sub)collection has no driver table; real Firestore
		// lists it as empty rather than erroring.
		if cerrors.IsNotFound(err) {
			writeJSON(w, http.StatusOK, listDocumentsResponse{})
			return
		}

		writeErr(w, err)
		return
	}

	mask := q["mask.fieldPaths"]

	out := listDocumentsResponse{NextPageToken: page.NextPageToken}

	for _, item := range page.Items {
		id, _ := item[fieldID].(string)
		doc := mapToDocument(item, p, id)
		applyFieldMask(&doc, mask)
		out.Documents = append(out.Documents, doc)
	}

	writeJSON(w, http.StatusOK, out)
}

// documentsPage returns one page of a collection. In document id order the
// driver pages it after the last document of the previous page; an orderBy
// needs the whole collection, and its token is an offset into the result.
func (h *Handler) documentsPage(ctx context.Context, table, orderBy, token string, size int) (pagination.Page[map[string]any], error) {
	var page pagination.Page[map[string]any]

	in := dbdriver.ScanInput{Table: table, Limit: size, PageToken: token}
	if orderBy != "" {
		in.Limit, in.PageToken = allResults, ""
	}

	result, err := h.db.Scan(ctx, in)
	if err != nil {
		return page, err
	}

	if orderBy == "" {
		return pagination.Page[map[string]any]{Items: result.Items, NextPageToken: result.NextPageToken}, nil
	}

	applyListOrderBy(result.Items, orderBy)

	page, err = pagination.Paginate(result.Items, token, size)
	if err != nil {
		return page, cerrors.Newf(cerrors.InvalidArgument, "invalid pageToken: %v", err)
	}

	return page, nil
}

// applyListOrderBy sorts items by a ListDocuments orderBy clause: a
// comma-separated list of field paths, each optionally suffixed " desc". An
// empty clause keeps the driver's default document-id order.
func applyListOrderBy(items []map[string]any, orderBy string) {
	orderBy = strings.TrimSpace(orderBy)
	if orderBy == "" {
		return
	}

	keys := parseOrderBy(orderBy)

	sort.SliceStable(items, func(i, j int) bool {
		return compareByKeys(items[i], items[j], keys) < 0
	})
}

// parseOrderBy turns "score desc, name" into resolved sort keys.
func parseOrderBy(orderBy string) []sortKey {
	terms := strings.Split(orderBy, ",")
	keys := make([]sortKey, 0, len(terms))

	for _, term := range terms {
		fields := strings.Fields(term)
		if len(fields) == 0 {
			continue
		}

		desc := len(fields) > 1 && strings.EqualFold(fields[1], "desc")
		keys = append(keys, sortKey{path: fields[0], desc: desc})
	}

	return keys
}

// applyFieldMask trims a document's fields to the requested mask paths. An
// empty mask leaves the document unchanged (all fields returned). A dotted mask
// path (e.g. "profile.age") projects the nested leaf, rebuilding the enclosing
// mapValues so sibling nested fields are excluded.
func applyFieldMask(doc *document, mask []string) {
	if len(mask) == 0 || doc.Fields == nil {
		return
	}

	kept := make(map[string]value, len(mask))

	for _, path := range mask {
		projectFieldPath(doc.Fields, kept, splitFieldPath(path))
	}

	doc.Fields = kept
}

// projectFieldPath copies the value at segs from src into dst, materializing
// nested mapValues along the way. A missing path is skipped.
func projectFieldPath(src, dst map[string]value, segs []string) {
	head := segs[0]

	sv, ok := src[head]
	if !ok {
		return
	}

	if len(segs) == 1 {
		dst[head] = sv
		return
	}

	if sv.MapValue == nil {
		return
	}

	node, exists := dst[head]
	if !exists || node.MapValue == nil {
		node = value{MapValue: &mapValue{Fields: make(map[string]value)}}
		dst[head] = node
	}

	projectFieldPath(sv.MapValue.Fields, node.MapValue.Fields, segs[1:])
}

// atoiOr parses s as an int, returning def when s is empty or invalid.
func atoiOr(s string, def int) int {
	if s == "" {
		return def
	}

	if n, err := strconv.Atoi(s); err == nil {
		return n
	}

	return def
}

func (h *Handler) updateDocument(w http.ResponseWriter, r *http.Request, p firestorePath) {
	var inDoc document

	if !decodeJSON(w, r, &inDoc) {
		return
	}

	if inDoc.Name != "" {
		if aerr := checkNames(p, inDoc.Name); aerr != nil {
			aerr.write(w)
			return
		}
	}

	// Hold commitMu so the precondition check and the write are one atomic
	// section relative to every :commit and other PATCH/DELETE.
	h.commitMu.Lock()
	defer h.commitMu.Unlock()

	existing, err := h.db.GetItem(r.Context(), p.tableKey(), map[string]any{fieldID: p.documentID})
	if err != nil && !cerrors.IsNotFound(err) {
		writeErr(w, err)
		return
	}

	exists := err == nil

	pc, ok := preconditionFromQuery(w, r)
	if !ok {
		return
	}

	if aerr := checkPrecondition(pc, exists, existingUpdateTime(existing), p.documentName()); aerr != nil {
		aerr.write(w)
		return
	}

	if aerr := validateDocumentPath(p.collection, p.documentID); aerr != nil {
		aerr.write(w)
		return
	}

	item := fieldsToMap(inDoc.Fields)
	item[fieldID] = p.documentID

	// With an updateMask, real Firestore merges: only the masked field paths are
	// written; every other stored field is preserved. A masked path absent from
	// the body is a field delete. Without a mask, the document is replaced
	// wholesale. createTime is preserved from the existing document either way.
	if mask := r.URL.Query()["updateMask.fieldPaths"]; len(mask) > 0 {
		item = mergeMasked(existing, item, p.documentID, mask)
	}

	stampTimes(item, existing, h.commitTime())

	h.ensureCollection(r.Context(), p.tableKey())

	if err := h.db.PutItem(r.Context(), p.tableKey(), item); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, mapToDocument(item, p, p.documentID))
}

// deleteDocument handles the raw DELETE verb. Real Firestore's DeleteDocument
// is idempotent: deleting a document that does not exist succeeds, so a
// NotFound from the driver (a missing document, or a never-written collection)
// is swallowed. When currentDocument.exists / currentDocument.updateTime query
// preconditions are supplied they are enforced first, like a Delete write in
// :commit (exists=true on a missing document is NOT_FOUND, a stale updateTime
// is FAILED_PRECONDITION).
func (h *Handler) deleteDocument(w http.ResponseWriter, r *http.Request, p firestorePath) {
	pc, ok := preconditionFromQuery(w, r)
	if !ok {
		return
	}

	h.commitMu.Lock()
	defer h.commitMu.Unlock()

	if pc != nil {
		existing, err := h.db.GetItem(r.Context(), p.tableKey(), map[string]any{fieldID: p.documentID})
		if err != nil && !cerrors.IsNotFound(err) {
			writeErr(w, err)
			return
		}

		if aerr := checkPrecondition(pc, err == nil, existingUpdateTime(existing), p.documentName()); aerr != nil {
			aerr.write(w)
			return
		}
	}

	if err := h.db.DeleteItem(r.Context(), p.tableKey(), map[string]any{fieldID: p.documentID}); err != nil && !cerrors.IsNotFound(err) {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

// preconditionFromQuery reads the REST form of a Precondition from the
// currentDocument.exists and currentDocument.updateTime query parameters. It
// returns nil when neither is present, and writes a 400 INVALID_ARGUMENT and
// returns false when a value does not parse.
func preconditionFromQuery(w http.ResponseWriter, r *http.Request) (*precondition, bool) {
	q := r.URL.Query()
	pc := &precondition{}

	if q.Has("currentDocument.exists") {
		v := q.Get("currentDocument.exists")
		b, err := strconv.ParseBool(v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid currentDocument.exists: "+v)
			return nil, false
		}

		pc.Exists = &b
	}

	if q.Has("currentDocument.updateTime") {
		v := q.Get("currentDocument.updateTime")
		if _, err := time.Parse(time.RFC3339Nano, v); err != nil {
			invalidArgument("invalid currentDocument.updateTime: " + v).write(w)
			return nil, false
		}

		pc.UpdateTime = &v
	}

	if pc.Exists == nil && pc.UpdateTime == nil {
		return nil, true
	}

	return pc, true
}

// commitTime is the timestamp stamped on a write. Firestore timestamps have
// microsecond precision, so it is truncated: the updateTime a client reads
// back and echoes in a precondition then matches the stored value exactly. Like
// Firestore's, commit times strictly increase, even under a frozen clock.
func (h *Handler) commitTime() time.Time {
	h.timeMu.Lock()
	defer h.timeMu.Unlock()

	now := h.clock.Now().UTC().Truncate(time.Microsecond)
	if !now.After(h.lastCommit) {
		now = h.lastCommit.Add(time.Microsecond)
	}

	h.lastCommit = now

	return now
}

// readTime is the microsecond-precision timestamp reported on reads.
func (h *Handler) readTime() string {
	return h.clock.Now().UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
}

// mapToDocument converts a driver-shaped item map into a Firestore document.
// createTime/updateTime are read from the stored item so repeated reads of an
// unchanged document return stable commit timestamps (real Firestore behavior),
// rather than being regenerated on every read.
func mapToDocument(item map[string]any, p firestorePath, id string) document {
	return document{
		Name: fmt.Sprintf("projects/%s/databases/%s/documents/%s/%s",
			p.project, p.database, p.collection, id),
		Fields:     mapToFields(item),
		CreateTime: storedTime(item, fieldCreateTime),
		UpdateTime: storedTime(item, fieldUpdateTime),
	}
}

// storedTime formats a reserved timestamp key as an RFC3339 string, or "" for
// an item that carries no commit time (one written through the Go library
// rather than the wire), so the field is omitted rather than invented.
func storedTime(item map[string]any, key string) string {
	if t, ok := item[key].(time.Time); ok {
		return t.UTC().Format(time.RFC3339Nano)
	}

	return ""
}

// stampTimes records commit timestamps on item before it is written. On a
// first write (no existing document) createTime and updateTime are both now;
// on an overwrite/update createTime is preserved from the existing document so
// it stays stable while updateTime advances.
func stampTimes(item, existing map[string]any, now time.Time) {
	if ct, ok := existing[fieldCreateTime].(time.Time); ok {
		item[fieldCreateTime] = ct
	} else {
		item[fieldCreateTime] = now
	}

	item[fieldUpdateTime] = now
}

// mapToFields converts a driver item map to typed Firestore field values,
// excluding the synthetic id field that we use as a primary key.
func mapToFields(item map[string]any) map[string]value {
	if len(item) == 0 {
		return nil
	}

	fields := make(map[string]value, len(item))

	for k, v := range item {
		if isReservedKey(k) {
			continue
		}

		fields[k] = goValueToFirestore(v)
	}

	if len(fields) == 0 {
		return nil
	}

	return fields
}

// fieldsToMap converts Firestore typed field values back into a Go map.
func fieldsToMap(fields map[string]value) map[string]any {
	out := make(map[string]any, len(fields))

	for k, v := range fields {
		out[k] = firestoreValueToGo(v)
	}

	return out
}

// goValueToFirestore picks the correct typed wrapper for a Go value.
func goValueToFirestore(v any) value {
	if tv, ok := goTypedToFirestore(v); ok {
		return tv
	}

	switch x := v.(type) {
	case string:
		return value{StringValue: &x}
	case bool:
		return value{BooleanValue: &x}
	case int, int32, int64:
		return goIntToFirestore(x)
	case float64:
		// A float always re-encodes as doubleValue so an integer-valued double
		// (30.0) round-trips as float64, not int64.
		return value{DoubleValue: &x}
	case []any:
		return goArrayToFirestore(x)
	case map[string]any:
		return goMapToFirestore(x)
	case nil:
		nullStr := "NULL_VALUE"

		return value{NullValue: &nullStr}
	default:
		s := fmt.Sprintf("%v", x)

		return value{StringValue: &s}
	}
}

// goTypedToFirestore encodes the non-primitive Firestore value types
// (timestamp, bytes, reference, geo point) whose Go carriers must round-trip
// without decaying to a string. It reports false for anything it does not own.
func goTypedToFirestore(v any) (value, bool) {
	switch x := v.(type) {
	case time.Time:
		s := x.UTC().Format(time.RFC3339Nano)

		return value{TimestampValue: &s}, true
	case []byte:
		s := base64.StdEncoding.EncodeToString(x)

		return value{BytesValue: &s}, true
	case reference:
		s := string(x)

		return value{ReferenceValue: &s}, true
	case *geoPoint:
		return value{GeoPointValue: x}, true
	case geoPoint:
		gp := x

		return value{GeoPointValue: &gp}, true
	default:
		return value{}, false
	}
}

func goIntToFirestore(x any) value {
	var n int64

	switch v := x.(type) {
	case int:
		n = int64(v)
	case int32:
		n = int64(v)
	case int64:
		n = v
	}

	s := strconv.FormatInt(n, 10)

	return value{IntegerValue: &s}
}

func goArrayToFirestore(x []any) value {
	arr := arrayValue{Values: make([]value, len(x))}

	for i, el := range x {
		arr.Values[i] = goValueToFirestore(el)
	}

	return value{ArrayValue: &arr}
}

func goMapToFirestore(x map[string]any) value {
	m := mapValue{Fields: make(map[string]value, len(x))}

	for k, mv := range x {
		m.Fields[k] = goValueToFirestore(mv)
	}

	return value{MapValue: &m}
}

//nolint:gocritic // v is by-design a value type for the field unmarshaller
func firestoreValueToGo(v value) any {
	if x := firestoreScalarToGo(v); x != skipScalar {
		return x
	}

	switch {
	case v.ArrayValue != nil:
		out := make([]any, len(v.ArrayValue.Values))
		for i, el := range v.ArrayValue.Values {
			out[i] = firestoreValueToGo(el)
		}

		return out
	case v.MapValue != nil:
		out := make(map[string]any, len(v.MapValue.Fields))
		for k, mv := range v.MapValue.Fields {
			out[k] = firestoreValueToGo(mv)
		}

		return out
	}

	return nil
}

// skipScalar is a sentinel returned by firestoreScalarToGo to mean: this
// value is not a scalar, try the composite branches.
//
//nolint:gochecknoglobals // sentinel value
var skipScalar = struct{}{}

//nolint:gocritic // v is by-design a value type for the field unmarshaller
func firestoreScalarToGo(v value) any {
	switch {
	case v.StringValue != nil:
		return *v.StringValue
	case v.BooleanValue != nil:
		return *v.BooleanValue
	case v.IntegerValue != nil:
		if n, err := strconv.ParseInt(*v.IntegerValue, 10, 64); err == nil {
			return n
		}

		return *v.IntegerValue
	case v.DoubleValue != nil:
		return *v.DoubleValue
	case v.NullValue != nil:
		return nil
	}

	if x, ok := firestoreTypedScalarToGo(v); ok {
		return x
	}

	return skipScalar
}

// firestoreTypedScalarToGo decodes the non-primitive scalar value types
// (timestamp, bytes, reference, geo point) into Go carriers that re-encode
// losslessly. It reports false when v holds none of them.
//
//nolint:gocritic // v is by-design a value type for the field unmarshaller
func firestoreTypedScalarToGo(v value) (any, bool) {
	switch {
	case v.TimestampValue != nil:
		if t, err := time.Parse(time.RFC3339Nano, *v.TimestampValue); err == nil {
			return t, true
		}

		return *v.TimestampValue, true
	case v.BytesValue != nil:
		if b, err := decodeBytes(*v.BytesValue); err == nil {
			return b, true
		}

		return *v.BytesValue, true
	case v.ReferenceValue != nil:
		return reference(*v.ReferenceValue), true
	case v.GeoPointValue != nil:
		return v.GeoPointValue, true
	default:
		return nil, false
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid JSON: "+err.Error())
		return false
	}

	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, statusCode, msg string) {
	wire.NoteError(w, statusCode, msg)
	writeJSON(w, status, errorEnvelope{
		Error: errorBody{
			Code:    status,
			Message: msg,
			Status:  statusCode,
		},
	})
}

// writeErr maps a driver error to its Firestore wire shape. It surfaces
// cerrors.Message(err) rather than err.Error(): the latter prepends the
// internal cloudemu code name ("NotFound: ...") and, for a few driver errors,
// embeds the raw namespaced driver table key (project+database+collection
// joined with NUL bytes), neither of which a real Firestore error message
// ever contains.
func writeErr(w http.ResponseWriter, err error) { errFromDriver(err).write(w) }
