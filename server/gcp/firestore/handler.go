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
	"net/http"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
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
	errOtherListOrder = errStr("the token belongs to a list in another order")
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
	fieldID         = firestorevalue.KeyID
	fieldCreateTime = firestorevalue.KeyCreateTime
	fieldUpdateTime = firestorevalue.KeyUpdateTime
)

// isReservedKey reports whether k is a handler-internal item key that must not
// be emitted as a Firestore document field.
func isReservedKey(k string) bool {
	return k == fieldID || k == fieldCreateTime || k == fieldUpdateTime
}

// reference is the Go carrier for a referenceValue.
type reference = firestorevalue.Reference

// Handler serves Firestore REST API requests against a database driver.
type Handler struct {
	db   dbdriver.Database
	docs dbdriver.FirestoreDocuments // db's document writes and transactions, nil when it has none
}

// New returns a Firestore handler backed by db.
func New(db dbdriver.Database) *Handler {
	docs, _ := db.(dbdriver.FirestoreDocuments)

	return &Handler{db: db, docs: docs}
}

// serviceLabel is the googleapis host label of the API.
const serviceLabel = "firestore"

// databasesTemplate is the path template of a project's databases.
const databasesTemplate = "/v1/projects/{project}/" + segDatabases

// claims returns true for /v1/projects/.../databases/.../documents paths.
func (*Handler) claims(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/v1/projects/")
}

// Routes declares the data plane, which lives below a database.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, sharedpath.Routes(serviceLabel, h.claims,
		databasesTemplate+"/**",
	))
}

// ServeHTTP routes the request based on URL path shape.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.docs == nil {
		writeError(w, http.StatusNotImplemented, statusUnimplemented, "the database driver does not serve Firestore documents")
		return
	}

	if err := h.checkDatabase(r.URL.Path); err != nil {
		writeErr(w, err)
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
		h.beginTransaction(w, r, base)
	case "rollback":
		h.rollback(w, r)
	case "listCollectionIds":
		h.listCollectionIDs(w, r, base)
	default:
		writeError(w, http.StatusNotImplemented, statusUnimplemented, "action not implemented: "+action)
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

// batchGet handles POST .../documents:batchGet, the batched-read endpoint.
// The Go SDK's DocumentRef.Get / Transaction.Get both route through this
// endpoint (never the single-document GET verb), so it (not getDocument) is
// the read path that must feed the transaction registry.
type batchGetRequest struct {
	readSelector

	Documents []string `json:"documents"`
	Mask      *struct {
		FieldPaths []string `json:"fieldPaths"`
	} `json:"mask,omitempty"`
}

// batchGetResponseEntry mirrors google.firestore.v1.BatchGetDocumentsResponse.
// Only the first entry carries the id of a transaction the read started.
type batchGetResponseEntry struct {
	Found       *document `json:"found,omitempty"`
	Missing     string    `json:"missing,omitempty"`
	Transaction string    `json:"transaction,omitempty"`
	ReadTime    string    `json:"readTime"`
}

func (h *Handler) batchGet(w http.ResponseWriter, r *http.Request, base string) {
	var req batchGetRequest

	if !decodeJSON(w, r, &req) {
		return
	}

	scope := requestScope(base)

	res, err := h.docs.ReadDocuments(r.Context(), dbdriver.FirestoreRead{
		Project: scope.project, Database: scope.database, Transaction: req.Transaction,
		NewTransaction: req.newTransaction(), Names: req.Documents,
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	now := wireTime(res.ReadTime)

	// REST batchGet returns ONE JSON array containing an entry per requested
	// document; emitting separate arrays would truncate the client's decode
	// to the first entry.
	entries := make([]batchGetResponseEntry, 0, len(req.Documents))

	for i, item := range res.Items {
		if item == nil {
			entries = append(entries, batchGetResponseEntry{Missing: req.Documents[i], ReadTime: now})
			continue
		}

		scope.collection = res.Documents[i].Collection

		doc := mapToDocument(item, scope, res.Documents[i].ID)
		if req.Mask != nil {
			applyFieldMask(&doc, req.Mask.FieldPaths)
		}

		entries = append(entries, batchGetResponseEntry{Found: &doc, ReadTime: now})
	}

	if res.Transaction != "" {
		if len(entries) == 0 {
			entries = append(entries, batchGetResponseEntry{ReadTime: now})
		}

		entries[0].Transaction = res.Transaction
	}

	writeJSON(w, http.StatusOK, entries)
}

// allResults asks the driver for a whole collection; its zero limit is one page.
const allResults = 1 << 30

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

// lastPathSegment returns the final "/"-separated segment of a collection path,
// i.e. its collection id ("cities/SF/landmarks" → "landmarks").
func lastPathSegment(path string) string {
	if i := strings.LastIndex(path, "/"); i >= 0 {
		return path[i+1:]
	}

	return path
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
	p.documentID = r.URL.Query().Get("documentId")
	if p.documentID == "" {
		p.documentID = autoID()
	}

	var inDoc document

	if !decodeJSON(w, r, &inDoc) {
		return
	}

	exists := false

	res := h.writeDocument(w, r, p, &dbdriver.FirestoreWrite{
		Fields: fieldsToMap(inDoc.Fields), Precondition: &dbdriver.FirestorePrecondition{Exists: &exists},
	})
	if res != nil {
		writeJSON(w, http.StatusOK, mapToDocument(res.Item, p, p.documentID))
	}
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

	items, next, err := h.documentsPage(r.Context(), p, q.Get("orderBy"), q.Get("pageToken"), atoiOr(q.Get("pageSize"), 0))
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

	out := listDocumentsResponse{NextPageToken: next}

	for _, item := range items {
		id, _ := item[fieldID].(string)
		doc := mapToDocument(item, p, id)
		applyFieldMask(&doc, mask)
		out.Documents = append(out.Documents, doc)
	}

	writeJSON(w, http.StatusOK, out)
}

// documentsPage returns one page of a collection and the token of the next. In
// document id order the driver has its own token; that of an orderBy holds the
// ordered values of the last document.
func (h *Handler) documentsPage(
	ctx context.Context, p firestorePath, orderBy, token string, size int,
) (items []map[string]any, next string, err error) {
	if orderBy == "" {
		result, serr := h.db.Scan(ctx, dbdriver.ScanInput{Table: p.tableKey(), Limit: size, PageToken: token})
		if serr != nil {
			return nil, "", serr
		}

		return result.Items, result.NextPageToken, nil
	}

	order := parseOrderBy(orderBy)

	after, err := decodeListCursor(token, len(order)+1)
	if err != nil {
		return nil, "", cerrors.Newf(cerrors.InvalidArgument, "invalid pageToken: %v", err)
	}

	res, err := h.docs.ListOrdered(ctx, dbdriver.FirestoreList{
		Project: p.project, Database: p.database, Collection: p.collection, OrderBy: order, After: after, Limit: size,
	})
	if err != nil {
		return nil, "", err
	}

	return res.Items, encodeListCursor(res.Next), nil
}

// encodeListCursor is the page token of a position in an ordered list, "" for
// none.
func encodeListCursor(position []any) string {
	if len(position) == 0 {
		return ""
	}

	vals := make([]value, len(position))
	for i, v := range position {
		vals[i] = goValueToFirestore(v)
	}

	b, _ := json.Marshal(vals) // stored values always encode

	return pagination.EncodeKey(string(b))
}

// decodeListCursor returns the position a token from encodeListCursor holds,
// nil for the first page.
func decodeListCursor(token string, keys int) ([]any, error) {
	raw, err := pagination.DecodeKey(token)
	if err != nil || raw == "" {
		return nil, err
	}

	var vals []value
	if err := json.Unmarshal([]byte(raw), &vals); err != nil {
		return nil, err
	}

	if len(vals) != keys {
		return nil, errOtherListOrder
	}

	return goValues(vals), nil
}

// parseOrderBy reads "score desc, name".
func parseOrderBy(orderBy string) []dbdriver.FirestoreOrder {
	terms := strings.Split(orderBy, ",")
	order := make([]dbdriver.FirestoreOrder, 0, len(terms))

	for _, term := range terms {
		fields := strings.Fields(term)
		if len(fields) == 0 {
			continue
		}

		desc := len(fields) > 1 && strings.EqualFold(fields[1], "desc")
		order = append(order, dbdriver.FirestoreOrder{Path: fields[0], Descending: desc})
	}

	return order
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

	pc, ok := preconditionFromQuery(w, r)
	if !ok {
		return
	}

	write := dbdriver.FirestoreWrite{Name: inDoc.Name, Fields: fieldsToMap(inDoc.Fields), Precondition: pc}
	if mask := r.URL.Query()["updateMask.fieldPaths"]; len(mask) > 0 {
		write.Mask = fieldPaths(mask)
	}

	if res := h.writeDocument(w, r, p, &write); res != nil {
		writeJSON(w, http.StatusOK, mapToDocument(res.Item, p, p.documentID))
	}
}

// deleteDocument handles the raw DELETE verb. Like Firestore's DeleteDocument
// it succeeds for a document that does not exist, unless a precondition asks
// for one.
func (h *Handler) deleteDocument(w http.ResponseWriter, r *http.Request, p firestorePath) {
	pc, ok := preconditionFromQuery(w, r)
	if !ok {
		return
	}

	if res := h.writeDocument(w, r, p, &dbdriver.FirestoreWrite{Kind: dbdriver.FirestoreDelete, Precondition: pc}); res != nil {
		writeJSON(w, http.StatusOK, map[string]any{})
	}
}

// preconditionFromQuery reads the REST form of a Precondition from the
// currentDocument.exists and currentDocument.updateTime query parameters. It
// returns nil when neither is present, and writes a 400 INVALID_ARGUMENT and
// returns false when a value does not parse.
func preconditionFromQuery(w http.ResponseWriter, r *http.Request) (*dbdriver.FirestorePrecondition, bool) {
	q := r.URL.Query()
	pc := &dbdriver.FirestorePrecondition{}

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

		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			invalidArgument("invalid currentDocument.updateTime: " + v).write(w)
			return nil, false
		}

		pc.UpdateTime = &t
	}

	if pc.Exists == nil && pc.UpdateTime == nil {
		return nil, true
	}

	return pc, true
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
		return goValues(v.ArrayValue.Values)
	case v.MapValue != nil:
		out := make(map[string]any, len(v.MapValue.Fields))
		for k, mv := range v.MapValue.Fields {
			out[k] = firestoreValueToGo(mv)
		}

		return out
	}

	return nil
}

func goValues(vals []value) []any {
	out := make([]any, len(vals))
	for i := range vals {
		out[i] = firestoreValueToGo(vals[i])
	}

	return out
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

//nolint:gochecknoglobals // static lookup table
var compositeOpNames = map[int]compositeOp{1: compositeAnd, 2: compositeOr}

//nolint:gochecknoglobals // static lookup table
var unaryOpNames = map[int]unaryOp{2: "IS_NAN", 3: "IS_NULL", 4: "IS_NOT_NAN", 5: "IS_NOT_NULL"}
