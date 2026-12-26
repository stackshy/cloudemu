// This file implements the Firestore Admin API v1 (projects.databases and
// projects.databases.collectionGroups.indexes) as a second server.Handler that
// lives alongside the document data-plane Handler in this package.
//
// Real cloud.google.com/go/firestore/apiv1/admin clients (and the Terraform
// google_firestore_database / google_firestore_index resources) hit this
// handler the same way they hit firestore.googleapis.com:
//
//	POST   /v1/projects/{p}/databases?databaseId={db}                     : create database (LRO)
//	GET    /v1/projects/{p}/databases                                     : list databases
//	GET    /v1/projects/{p}/databases/{db}                                : get database
//	PATCH  /v1/projects/{p}/databases/{db}?updateMask=...                 : patch database (LRO)
//	DELETE /v1/projects/{p}/databases/{db}?etag=...                       : delete database (LRO)
//	GET/DELETE /v1/projects/{p}/databases/{db}/operations/{op}            : poll/delete LRO
//	GET    /v1/projects/{p}/databases/{db}/operations                     : list LROs
//	POST   /v1/projects/{p}/databases/{db}/collectionGroups/{cg}/indexes  : create index (LRO)
//	GET    /v1/projects/{p}/databases/{db}/collectionGroups/{cg}/indexes[/{i}] : list/get index
//	DELETE /v1/projects/{p}/databases/{db}/collectionGroups/{cg}/indexes/{i}   : delete index
//
// Routing note: the document Handler.Matches greedily claims every
// /v1/projects/ path. This admin handler is registered before it (see
// server/gcp/gcp.go) and its Matches claims only the admin shapes above; every
// path whose segment after databases/{db} is documents (or absent) is left to
// the data-plane handler, so the two coexist on one server without either
// shadowing the other.
package firestore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpfilter"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// Admin API path segments.
const (
	keyType             = "@type"
	defaultDatabaseID   = "(default)"
	segCollectionGroups = "collectionGroups"
	segIndexes          = "indexes"
	segFields           = "fields"
	segOperations       = "operations"
)

// Version-retention windows a database reports, in seconds: 7 days when
// point-in-time recovery is enabled, otherwise 1 hour, matching real Firestore.
const (
	retentionDisabledSeconds = 3600
	retentionEnabledSeconds  = 604800
)

// dbRecord is the stored metadata for one Firestore database. It carries only
// admin-plane configuration; document data lives in the separate data-plane
// driver and is unaffected by these records.
type dbRecord struct {
	project             string
	databaseID          string
	locationID          string
	dbType              string
	concurrencyMode     string
	appEngineMode       string
	pointInTimeRecovery string
	deleteProtection    string
	uid                 string
	etag                string
	createTime          time.Time
	updateTime          time.Time

	// Empty when never set; the database then reports no value for them.
	realtimeUpdates   string
	firestoreAccess   string
	mongodbDataAccess string
}

// operationRec is a completed long-running operation: the typed response a poll
// replays (already carrying its Any @type) plus its typed metadata (some
// clients read the created resource name out of metadata, e.g. the Terraform
// firestore_index resource reads metadata.index), keyed by the operation
// resource name.
type operationRec struct {
	response map[string]any
	metadata map[string]any
}

// AdminHandler serves the Firestore Admin API against in-memory metadata
// stores. It is wire-only (no driver): a database/index resource is a control-
// plane record, so the handler owns its own stores rather than delegating to a
// driver.
type AdminHandler struct {
	databases *memstore.Store[dbRecord]
	indexes   *memstore.Store[indexRecord]
	fields    *memstore.Store[fieldRecord]
	ops       *memstore.Store[operationRec]

	opSeq atomic.Uint64

	data    *Handler             // document plane, for database lifecycle and export/import
	objects storagedriver.Bucket // destination of exports, source of imports
}

// AdminOption configures an AdminHandler.
type AdminOption func(*AdminHandler)

// WithData connects the admin API to the document data plane, so databases it
// creates are served and can be exported and imported.
func WithData(data *Handler) AdminOption { return func(h *AdminHandler) { h.data = data } }

// WithObjectStore sets the Cloud Storage backend that export and import use.
func WithObjectStore(objects storagedriver.Bucket) AdminOption {
	return func(h *AdminHandler) { h.objects = objects }
}

// NewAdmin returns a Firestore Admin API handler with empty stores.
func NewAdmin(opts ...AdminOption) *AdminHandler {
	h := &AdminHandler{
		databases: memstore.New[dbRecord](),
		indexes:   memstore.New[indexRecord](),
		fields:    memstore.New[fieldRecord](),
		ops:       memstore.New[operationRec](),
	}

	for _, o := range opts {
		o(h)
	}

	if h.data != nil {
		if holder, ok := h.data.db.(adminStateHolder); ok {
			holder.RegisterAdminState(h)
		}
	}

	return h
}

// registry returns the data plane's database registry, when it keeps one.
func (h *AdminHandler) registry() (databaseRegistry, bool) {
	if h.data == nil {
		return nil, false
	}

	reg, ok := h.data.db.(databaseRegistry)

	return reg, ok
}

// databaseExists reports whether index and field operations may target a
// database: the (default) one, or any created through this API or restored.
func (h *AdminHandler) databaseExists(project, database string) bool {
	if database == defaultDatabaseID || h.databases.Has(dbKey(project, database)) {
		return true
	}

	reg, ok := h.registry()

	return ok && reg.DatabaseExists(project, database)
}

// allCollGroups is the collection group id that lists every group of a
// database, as gcloud does when no --collection-group is given.
const allCollGroups = "-"

// adminPath is a parsed Firestore Admin URL.
type adminPath struct {
	project      string
	database     string // "" for the databases collection
	operation    string // set for .../operations/{op}
	collGroup    string // set for .../collectionGroups/{cg}
	index        string // set for .../collectionGroups/{cg}/indexes/{i}
	field        string // set for .../collectionGroups/{cg}/fields/{f}
	isIndexColl  bool   // .../collectionGroups/{cg}/indexes (collection)
	isFieldColl  bool   // .../collectionGroups/{cg}/fields (collection)
	isDatabase   bool   // .../databases/{db} (resource, no sub-collection)
	isDatabases  bool   // .../databases (collection)
	isOpColl     bool   // .../operations (collection)
	isOperations bool   // .../operations/{op}
}

// parseAdminPath splits an admin URL into its components. It returns ok=false
// for any shape this handler does not own (notably the data-plane's
// .../documents paths), so Matches can defer those to the document handler.
func parseAdminPath(urlPath string) (adminPath, bool) {
	rest, ok := strings.CutPrefix(urlPath, "/v1/")
	if !ok {
		return adminPath{}, false
	}

	parts := strings.Split(rest, "/")
	// Minimum: projects/{p}/databases
	const minParts = 3
	if len(parts) < minParts || parts[0] != segProjects || parts[2] != segDatabases {
		return adminPath{}, false
	}

	p := adminPath{project: parts[1]}

	switch {
	case len(parts) == minParts: // projects/{p}/databases
		p.isDatabases = true
	case len(parts) == minParts+1: // projects/{p}/databases/{db}
		p.database = parts[3]
		p.isDatabase = true
	default:
		if !parseAdminSubPath(parts, &p) {
			return adminPath{}, false
		}
	}

	return p, true
}

// parseAdminSubPath handles paths below databases/{db}: operations and
// collectionGroups/.../indexes. It returns false for documents (data-plane) and
// any other unrecognized sub-resource.
func parseAdminSubPath(parts []string, p *adminPath) bool {
	p.database = parts[3]

	const (
		idxSub    = 4
		opNameLen = 6 // projects/p/databases/db/operations/op
	)

	switch parts[idxSub] {
	case segOperations:
		if len(parts) == idxSub+1 {
			p.isOpColl = true
			return true
		}

		if len(parts) != opNameLen {
			return false
		}

		p.operation = parts[5]
		p.isOperations = true

		return true
	case segCollectionGroups:
		return parseCollectionGroupPath(parts, p)
	default:
		// documents (data-plane) and anything else: not ours.
		return false
	}
}

// parseCollectionGroupPath dispatches a .../collectionGroups/{cg}/... path to the
// indexes or fields sub-surface parser. Any other (or truncated) sub-resource is
// not owned by the admin handler.
func parseCollectionGroupPath(parts []string, p *adminPath) bool {
	const kind = 6 // projects/p/databases/db/collectionGroups/cg/<kind>
	if len(parts) <= kind {
		return false
	}

	switch parts[kind] {
	case segIndexes:
		return parseIndexPath(parts, p)
	case segFields:
		return parseFieldPath(parts, p)
	default:
		return false
	}
}

// Matches claims exactly the Firestore Admin shapes and defers everything else
// (including the data-plane's .../documents paths) to the document handler.
func (*AdminHandler) Matches(r *http.Request) bool {
	if _, _, ok := parseTransferPath(r.URL.Path); ok {
		return true
	}

	// A colon custom-method suffix (e.g. databases/{db}:exportDocuments,
	// documents:commit) is never an admin CRUD path handled here.
	if strings.Contains(lastSegment(r.URL.Path), ":") {
		return false
	}

	_, ok := parseAdminPath(r.URL.Path)

	return ok
}

// lastSegment returns the final /-delimited segment of a URL path.
func lastSegment(urlPath string) string {
	if i := strings.LastIndex(urlPath, "/"); i >= 0 {
		return urlPath[i+1:]
	}

	return urlPath
}

// ServeHTTP dispatches an admin request by parsed shape and method.
func (h *AdminHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if target, verb, ok := parseTransferPath(r.URL.Path); ok {
		h.serveTransfer(w, r, &target, verb)
		return
	}

	p, ok := parseAdminPath(r.URL.Path)
	if !ok {
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unknown firestore admin path")
		return
	}

	switch {
	case p.isDatabases:
		h.serveDatabasesCollection(w, r, &p)
	case p.isDatabase:
		h.serveDatabaseResource(w, r, &p)
	case p.isOpColl:
		h.serveOperationsCollection(w, r, &p)
	case p.isOperations:
		h.serveOperation(w, r, &p)
	case p.isIndexColl:
		h.serveIndexCollection(w, r, &p)
	case p.isFieldColl:
		h.serveFieldCollection(w, r, &p)
	case p.field != "":
		h.serveFieldResource(w, r, &p)
	default: // index resource
		h.serveIndexResource(w, r, &p)
	}
}

// serveDatabasesCollection handles the databases collection: POST (create) and
// GET (list).
func (h *AdminHandler) serveDatabasesCollection(w http.ResponseWriter, r *http.Request, p *adminPath) {
	switch r.Method {
	case http.MethodPost:
		h.createDatabase(w, r, p)
	case http.MethodGet:
		h.listDatabases(w, p)
	default:
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
	}
}

// serveDatabaseResource handles a single database: GET/PATCH/DELETE.
func (h *AdminHandler) serveDatabaseResource(w http.ResponseWriter, r *http.Request, p *adminPath) {
	switch r.Method {
	case http.MethodGet:
		h.getDatabase(w, p)
	case http.MethodPatch:
		h.patchDatabase(w, r, p)
	case http.MethodDelete:
		h.deleteDatabase(w, r, p)
	default:
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
	}
}

// dbKey is the store key for a database resource name.
func dbKey(project, databaseID string) string {
	return "projects/" + project + "/databases/" + databaseID
}

// createDatabase implements FirestoreAdmin.CreateDatabase (an LRO). The
// databaseId comes from the query string; the request body carries the
// Database configuration.
func (h *AdminHandler) createDatabase(w http.ResponseWriter, r *http.Request, p *adminPath) {
	body, ok := decodeAdminBody(w, r)
	if !ok {
		return
	}

	databaseID := r.URL.Query().Get("databaseId")
	if databaseID == "" {
		databaseID = stringField(body, jsonName) // fall back to a name segment if present
	}

	if databaseID == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "databaseId is required")
		return
	}

	rec, err := buildDBRecord(p.project, databaseID, body)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if !h.databases.SetIfAbsent(dbKey(p.project, databaseID), rec) {
		gcprest.WriteCErr(w, cerrors.Newf(cerrors.AlreadyExists, "database %q already exists", databaseID))
		return
	}

	if reg, ok := h.registry(); ok {
		reg.RegisterDatabase(p.project, databaseID)
	}

	h.writeDoneOperation(w, p.project, databaseID, databaseAnyResponse(&rec))
}

// getDatabase implements FirestoreAdmin.GetDatabase.
func (h *AdminHandler) getDatabase(w http.ResponseWriter, p *adminPath) {
	rec, ok := h.databases.Get(dbKey(p.project, p.database))
	if !ok {
		gcprest.WriteCErr(w, cerrors.Newf(cerrors.NotFound, "database %q not found", p.database))
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, renderDatabase(&rec))
}

// listDatabases implements FirestoreAdmin.ListDatabases.
func (h *AdminHandler) listDatabases(w http.ResponseWriter, p *adminPath) {
	prefix := "projects/" + p.project + "/databases/"

	var out []map[string]any

	for _, key := range h.databases.Keys() {
		if !strings.HasPrefix(key, prefix) {
			continue
		}

		if rec, ok := h.databases.Get(key); ok {
			out = append(out, renderDatabase(&rec))
		}
	}

	resp := map[string]any{}
	if len(out) > 0 {
		resp["databases"] = out
	}

	gcprest.WriteJSON(w, http.StatusOK, resp)
}

// patchDatabase implements FirestoreAdmin.UpdateDatabase (an LRO). Fields named
// in updateMask (or, absent a mask, every field present in the body) are
// applied; enum values may arrive as strings or ints.
func (h *AdminHandler) patchDatabase(w http.ResponseWriter, r *http.Request, p *adminPath) {
	body, ok := decodeAdminBody(w, r)
	if !ok {
		return
	}

	mask, err := parseUpdateMask(r.URL.Query()["updateMask"], databaseMaskFields, databaseMaskReadOnly, databaseMaskSupported)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	// gcloud includes the resource name in updateMask even though it cannot change.
	// The URL already names the database, so the body may leave the name out.
	if name := stringField(body, jsonName); mask[jsonName] && name != "" && name != dbKey(p.project, p.database) {
		gcprest.WriteCErr(w, cerrors.Newf(cerrors.InvalidArgument,
			"cannot update field %q: resource name %q must match %q", jsonName, name, dbKey(p.project, p.database)))
		return
	}

	// Only a type change depends on the documents, so scan them only then.
	empty := false

	if maskWants(mask, jsonType, body) {
		if empty, err = h.databaseEmpty(r.Context(), p); err != nil {
			gcprest.WriteCErr(w, err)
			return
		}
	}

	updated, applyErr := h.applyDatabasePatch(p, body, mask, empty)
	if applyErr != nil {
		writeAdminErr(w, applyErr)
		return
	}

	h.writeDoneOperation(w, p.project, p.database, databaseAnyResponse(&updated))
}

// writeAdminErr writes a Firestore Admin error response. FailedPrecondition
// maps to HTTP 400 per google.rpc.Code (matching the data plane), while other
// codes delegate to gcprest.WriteCErr.
func writeAdminErr(w http.ResponseWriter, err error) {
	if cerrors.IsFailedPrecondition(err) {
		gcprest.WriteError(w, http.StatusBadRequest, "failedPrecondition", cerrors.Message(err))
		return
	}

	gcprest.WriteCErr(w, err)
}

// databaseEmpty reports whether a database holds no documents.
func (h *AdminHandler) databaseEmpty(ctx context.Context, p *adminPath) (bool, error) {
	if h.data == nil {
		return true, nil
	}

	docs, err := h.data.exportedDocuments(ctx, p, nil)

	return len(docs) == 0, err
}

// applyDatabasePatch mutates the stored record of p's database per body+mask
// and returns the new record; empty says whether it holds no documents. It is
// a single store Update so concurrent patches don't lose writes.
func (h *AdminHandler) applyDatabasePatch(
	p *adminPath, body map[string]any, mask map[string]bool, empty bool,
) (dbRecord, error) {
	var (
		next     dbRecord
		patchErr error
	)

	found := h.databases.Update(dbKey(p.project, p.database), func(cur dbRecord) dbRecord {
		updated, err := patchDBRecord(&cur, body, mask, empty)
		if err != nil {
			patchErr = err
			return cur
		}

		next = updated

		return updated
	})
	if !found {
		return dbRecord{}, cerrors.Newf(cerrors.NotFound, "database %q not found", p.database)
	}

	if patchErr != nil {
		return dbRecord{}, patchErr
	}

	return next, nil
}

// deleteDatabase implements FirestoreAdmin.DeleteDatabase (an LRO). A database
// with delete protection enabled cannot be deleted; a supplied etag must match.
func (h *AdminHandler) deleteDatabase(w http.ResponseWriter, r *http.Request, p *adminPath) {
	key := dbKey(p.project, p.database)

	rec, ok := h.databases.Get(key)
	if !ok {
		gcprest.WriteCErr(w, cerrors.Newf(cerrors.NotFound, "database %q not found", p.database))
		return
	}

	if etag := r.URL.Query().Get("etag"); etag != "" && etag != rec.etag {
		gcprest.WriteCErr(w, cerrors.New(cerrors.FailedPrecondition, "etag mismatch"))
		return
	}

	if rec.deleteProtection == deleteProtectionEnabled {
		gcprest.WriteCErr(w, cerrors.Newf(cerrors.FailedPrecondition,
			"database %q has delete protection enabled", p.database))

		return
	}

	h.databases.Delete(key)
	h.dropDatabaseRecords(key)

	if reg, ok := h.registry(); ok {
		reg.DropDatabase(p.project, p.database)
	}

	// DeleteDatabase's LRO response is the deleted Database.
	h.writeDoneOperation(w, p.project, p.database, databaseAnyResponse(&rec))
}

// dropDatabaseRecords removes the index and field records of a deleted
// database, so a database recreated under the same id starts without them.
func (h *AdminHandler) dropDatabaseRecords(database string) {
	prefix := database + "/" + segCollectionGroups + "/"

	for _, key := range h.indexes.Keys() {
		if strings.HasPrefix(key, prefix) {
			h.indexes.Delete(key)
		}
	}

	for _, key := range h.fields.Keys() {
		if strings.HasPrefix(key, prefix) {
			h.fields.Delete(key)
		}
	}
}

// serveOperationsCollection handles GET on a database's operations collection
// (projects.databases.operations.list).
func (h *AdminHandler) serveOperationsCollection(w http.ResponseWriter, r *http.Request, p *adminPath) {
	if r.Method != http.MethodGet {
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		return
	}

	h.listOperations(w, r, p)
}

// listOperations implements google.longrunning.Operations.ListOperations for a
// database.
func (h *AdminHandler) listOperations(w http.ResponseWriter, r *http.Request, p *adminPath) {
	prefix := "projects/" + p.project + "/databases/" + p.database + "/" + segOperations + "/"

	var ops []map[string]any

	for _, key := range h.ops.Keys() {
		if !strings.HasPrefix(key, prefix) {
			continue
		}

		if rec, ok := h.ops.Get(key); ok {
			ops = append(ops, doneOperationJSON(key, rec.response, rec.metadata))
		}
	}

	writeAdminList(w, r, segOperations, ops, jsonName, "done", "metadata", "response", "error")
}

// writeAdminList writes the page of items that the filter, pageSize and
// pageToken parameters select, sorted by resource name, under key. The filter
// may only name filterFields. Without a pageSize the page holds every result.
// An empty list is omitted per proto3 JSON rules.
func writeAdminList(
	w http.ResponseWriter, r *http.Request, key string, items []map[string]any, filterFields ...string,
) {
	q := r.URL.Query()

	filter, err := gcpfilter.CompileAIP(q.Get("filter"), filterFields...)
	if err != nil {
		gcprest.WriteCErr(w, cerrors.Newf(cerrors.InvalidArgument,
			"invalid filter %q; supported fields: %s", q.Get("filter"), strings.Join(filterFields, ", ")))
		return
	}

	size, err := parsePageSize(q.Get("pageSize"), len(items))
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	kept := make([]map[string]any, 0, len(items))

	for _, item := range items {
		if filter.Match(item) {
			kept = append(kept, item)
		}
	}

	name := func(item map[string]any) string { return stringField(item, jsonName) }

	page, next, err := gcplist.Page(kept, name, gcplist.Params{Size: size, Token: q.Get("pageToken")})
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, err.Error()))
		return
	}

	out := map[string]any{}
	if len(page) > 0 {
		out[key] = page
	}

	if next != "" {
		out["nextPageToken"] = next
	}

	gcprest.WriteJSON(w, http.StatusOK, out)
}

// parsePageSize parses the pageSize of a query parameter or JSON body, an int32.
// Absent or zero means def.
func parsePageSize(raw string, def int) (int, error) {
	if raw == "" {
		return def, nil
	}

	n, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || n < 0 {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "invalid pageSize %q: must be a non-negative integer", raw)
	}

	if n == 0 {
		return def, nil
	}

	return int(n), nil
}

// serveOperation handles GET (poll) and DELETE on an admin operation name.
func (h *AdminHandler) serveOperation(w http.ResponseWriter, r *http.Request, p *adminPath) {
	name := "projects/" + p.project + "/databases/" + p.database + "/operations/" + p.operation

	switch r.Method {
	case http.MethodGet:
		rec, ok := h.ops.Get(name)
		if !ok {
			gcprest.WriteError(w, http.StatusNotFound, "notFound", "operation "+name+" not found")
			return
		}

		gcprest.WriteJSON(w, http.StatusOK, doneOperationJSON(name, rec.response, rec.metadata))
	case http.MethodDelete:
		if !h.ops.Delete(name) {
			gcprest.WriteError(w, http.StatusNotFound, "notFound", "operation "+name+" not found")
			return
		}

		gcprest.WriteJSON(w, http.StatusOK, map[string]any{})
	default:
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
	}
}

// writeDoneOperation records a completed operation whose Any response is
// resp (already carrying its @type) and writes the operation envelope. Because
// every CloudEmu mutation completes synchronously the operation is returned
// already done; it is also stored so a client that polls the operation name
// resolves the same done result.
func (h *AdminHandler) writeDoneOperation(w http.ResponseWriter, project, database string, resp map[string]any) {
	h.writeDoneOperationMeta(w, project, database, resp, nil)
}

// writeDoneOperationMeta is writeDoneOperation with typed operation metadata
// (nil when the operation carries none).
func (h *AdminHandler) writeDoneOperationMeta(
	w http.ResponseWriter, project, database string, resp, metadata map[string]any,
) {
	name := "projects/" + project + "/databases/" + database + "/operations/" + h.nextOpID()
	h.ops.Set(name, operationRec{response: resp, metadata: metadata})
	gcprest.WriteJSON(w, http.StatusOK, doneOperationJSON(name, resp, metadata))
}

// nextOpID returns a unique operation id.
func (h *AdminHandler) nextOpID() string {
	return strconv.FormatUint(h.opSeq.Add(1), 10) + "-" + randHex()
}

// doneOperationJSON builds a completed google.longrunning.Operation envelope.
func doneOperationJSON(name string, response, metadata map[string]any) map[string]any {
	out := map[string]any{
		"name":     name,
		"done":     true,
		"response": response,
	}

	if metadata != nil {
		out["metadata"] = metadata
	}

	return out
}

// decodeAdminBody reads a JSON object body into a generic map. An empty body is
// treated as an empty object (create/patch may legitimately omit optional
// fields). It writes a 400 and returns ok=false on malformed JSON.
func decodeAdminBody(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	var body map[string]any

	dec := json.NewDecoder(r.Body)

	if err := dec.Decode(&body); err != nil {
		if err.Error() == "EOF" {
			return map[string]any{}, true
		}

		gcprest.WriteError(w, http.StatusBadRequest, "invalid", err.Error())

		return nil, false
	}

	if body == nil {
		body = map[string]any{}
	}

	return body, true
}

const (
	databaseMaskSupported = "name, type, concurrencyMode, appEngineIntegrationMode, pointInTimeRecoveryEnablement, " +
		"deleteProtectionState, realtimeUpdatesMode, firestoreDataAccessMode, mongodbCompatibleDataAccessMode, etag"
	fieldMaskSupported = "indexConfig, ttlConfig"

	maskReasonOutputOnly = "output-only"
	maskReasonImmutable  = "immutable"
	maskReasonIdentifier = "resource name cannot be changed"
)

//nolint:gochecknoglobals // static updateMask lookup tables mapping camelCase and snake_case paths to canonical camelCase.
var (
	databaseMaskFields = map[string]string{
		jsonName:                              jsonName,
		jsonType:                              jsonType,
		jsonConcurrencyMode:                   jsonConcurrencyMode,
		"concurrency_mode":                    jsonConcurrencyMode,
		jsonAppEngineIntegrationMode:          jsonAppEngineIntegrationMode,
		"app_engine_integration_mode":         jsonAppEngineIntegrationMode,
		jsonPointInTimeRecovery:               jsonPointInTimeRecovery,
		"point_in_time_recovery_enablement":   jsonPointInTimeRecovery,
		jsonDeleteProtectionState:             jsonDeleteProtectionState,
		"delete_protection_state":             jsonDeleteProtectionState,
		jsonRealtimeUpdatesMode:               jsonRealtimeUpdatesMode,
		"realtime_updates_mode":               jsonRealtimeUpdatesMode,
		jsonFirestoreDataAccessMode:           jsonFirestoreDataAccessMode,
		"firestore_data_access_mode":          jsonFirestoreDataAccessMode,
		jsonMongodbDataAccessMode:             jsonMongodbDataAccessMode,
		"mongodb_compatible_data_access_mode": jsonMongodbDataAccessMode,
		jsonEtag:                              jsonEtag,
	}

	// Known Database schema fields that cannot be updated via databases.patch.
	// cmekConfig is fixed at creation: "You can't enable CMEK on existing
	// databases" (https://cloud.google.com/firestore/native/docs/cmek).
	databaseMaskReadOnly = map[string]string{
		jsonLocationID:             maskReasonImmutable,
		"location_id":              maskReasonImmutable,
		"databaseEdition":          maskReasonImmutable,
		"database_edition":         maskReasonImmutable,
		"tags":                     maskReasonImmutable,
		"cmekConfig":               maskReasonImmutable,
		"cmek_config":              maskReasonImmutable,
		jsonUID:                    maskReasonOutputOnly,
		jsonCreateTime:             maskReasonOutputOnly,
		"create_time":              maskReasonOutputOnly,
		jsonUpdateTime:             maskReasonOutputOnly,
		"update_time":              maskReasonOutputOnly,
		"deleteTime":               maskReasonOutputOnly,
		"delete_time":              maskReasonOutputOnly,
		jsonVersionRetentionPeriod: maskReasonOutputOnly,
		"version_retention_period": maskReasonOutputOnly,
		jsonEarliestVersionTime:    maskReasonOutputOnly,
		"earliest_version_time":    maskReasonOutputOnly,
		"keyPrefix":                maskReasonOutputOnly,
		"key_prefix":               maskReasonOutputOnly,
		"previousId":               maskReasonOutputOnly,
		"previous_id":              maskReasonOutputOnly,
		"sourceInfo":               maskReasonOutputOnly,
		"source_info":              maskReasonOutputOnly,
		"freeTier":                 maskReasonOutputOnly,
		"free_tier":                maskReasonOutputOnly,
	}

	fieldMaskFields = map[string]string{
		jsonIndexConfig: jsonIndexConfig,
		"index_config":  jsonIndexConfig,
		jsonTTLConfig:   jsonTTLConfig,
		"ttl_config":    jsonTTLConfig,
	}

	fieldMaskReadOnly = map[string]string{
		jsonName: maskReasonIdentifier,
	}
)

// parseUpdateMask parses updateMask query values (comma-separated or repeated)
// against allowed field names (camelCase and snake_case), normalizing each to
// its canonical camelCase name. An empty mask returns nil, which patch treats
// as "apply every supported field present in the body". Known output-only or
// immutable paths fail with InvalidArgument explaining why they cannot be
// updated; unknown paths fail with InvalidArgument as invalid per
// google.protobuf.FieldMask rules.
func parseUpdateMask(values []string, allowed, readOnly map[string]string, supported string) (map[string]bool, error) {
	var out map[string]bool

	for _, raw := range values {
		for _, f := range strings.Split(raw, ",") {
			f = strings.TrimSpace(f)
			if f == "" {
				continue
			}

			canonical, err := resolveMaskField(f, allowed, readOnly, supported)
			if err != nil {
				return nil, err
			}

			if out == nil {
				out = map[string]bool{}
			}

			out[canonical] = true
		}
	}

	return out, nil
}

// resolveMaskField maps one updateMask path to its canonical name, returning a
// descriptive InvalidArgument error for known non-updatable schema fields or an
// invalid-path error for unknown ones.
func resolveMaskField(field string, allowed, readOnly map[string]string, supported string) (string, error) {
	if canonical, ok := allowed[field]; ok {
		return canonical, nil
	}

	// A nested path (cmekConfig.kmsKeyName) is as fixed as the field that holds it.
	root, _, _ := strings.Cut(field, ".")
	if reason, ok := readOnly[root]; ok {
		return "", cerrors.Newf(cerrors.InvalidArgument,
			"cannot update field %q: %s; supported paths: %s", field, reason, supported)
	}

	return "", cerrors.Newf(cerrors.InvalidArgument,
		"invalid updateMask path %q; supported paths: %s", field, supported)
}

// randHex returns 8 random hex characters for operation/uid suffixes.
func randHex() string {
	var b [4]byte

	if _, err := rand.Read(b[:]); err != nil {
		return "0"
	}

	return hex.EncodeToString(b[:])
}
