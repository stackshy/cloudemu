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
//	POST   /v1/projects/{p}/databases/{db}/collectionGroups/{cg}/indexes  : create index (LRO)
//	GET    /v1/projects/{p}/databases/{db}/collectionGroups/{cg}/indexes[/{i}] : list/get index
//	DELETE /v1/projects/{p}/databases/{db}/collectionGroups/{cg}/indexes/{i}   : delete index
//
// Routing note: this handler's route claims only the admin shapes above. A path
// whose segment after databases/{db} is documents belongs to the data-plane
// handler.
package firestore

import (
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// Admin API path segments.
const (
	segCollectionGroups = "collectionGroups"
	segIndexes          = "indexes"
	segFields           = "fields"
)

// AdminHandler serves the Firestore Admin API over the driver's
// dbdriver.FirestoreAdmin.
type AdminHandler struct {
	data    *Handler             // document plane, source and target of export/import
	objects storagedriver.Bucket // destination of exports, source of imports
}

// AdminOption configures an AdminHandler.
type AdminOption func(*AdminHandler)

// WithData connects the admin API to the document data plane, whose driver
// holds the databases, indexes and fields.
func WithData(data *Handler) AdminOption { return func(h *AdminHandler) { h.data = data } }

// WithObjectStore sets the Cloud Storage backend that export and import use.
func WithObjectStore(objects storagedriver.Bucket) AdminOption {
	return func(h *AdminHandler) { h.objects = objects }
}

// NewAdmin returns a Firestore Admin API handler. Without a driver that has an
// admin API every call is 501.
func NewAdmin(opts ...AdminOption) *AdminHandler {
	h := &AdminHandler{}

	for _, o := range opts {
		o(h)
	}

	return h
}

// admin is the admin API of the document plane's driver, nil without one.
func (h *AdminHandler) admin() dbdriver.FirestoreAdmin {
	if h.data == nil {
		return nil
	}

	a, _ := h.data.db.(dbdriver.FirestoreAdmin)

	return a
}

// adminPath is a parsed Firestore Admin URL.
type adminPath struct {
	project     string
	database    string // "" for the databases collection
	collGroup   string // set for .../collectionGroups/{cg}
	index       string // set for .../collectionGroups/{cg}/indexes/{i}
	field       string // set for .../collectionGroups/{cg}/fields/{f}
	isIndexColl bool   // .../collectionGroups/{cg}/indexes (collection)
	isFieldColl bool   // .../collectionGroups/{cg}/fields (collection)
	isDatabase  bool   // .../databases/{db} (resource, no sub-collection)
	isDatabases bool   // .../databases (collection)
}

// parseAdminPath splits an admin URL into its components. It returns ok=false
// for any shape this handler does not own (notably the data-plane's
// .../documents paths), so the route can defer those to the document handler.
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

// parseAdminSubPath handles paths below databases/{db}/collectionGroups. It
// returns false for documents (data-plane) and any other sub-resource.
func parseAdminSubPath(parts []string, p *adminPath) bool {
	p.database = parts[3]

	const idxSub = 4

	return parts[idxSub] == segCollectionGroups && parseCollectionGroupPath(parts, p)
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

// claims accepts exactly the Firestore Admin shapes and defers everything else
// (including the data-plane's .../documents paths) to the document handler.
func (*AdminHandler) claims(r *http.Request) bool {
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

// Routes declares the databases with their indexes and fields. The routes are
// more exact than the data plane's.
func (h *AdminHandler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, sharedpath.Routes(serviceLabel, h.claims,
		databasesTemplate,
		databasesTemplate+"/{database}",
		databasesTemplate+"/{database}/"+segCollectionGroups+"/**",
		databasesTemplate+"/{database}/"+segOperations+"/**",
	))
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
	if h.admin() == nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "this backend has no Firestore Admin API"))
		return
	}

	if target, verb, ok := parseTransferPath(r.URL.Path); ok {
		h.serveTransfer(w, r, &target, verb)
		return
	}

	p, ok := parseAdminPath(r.URL.Path)
	if !ok {
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unknown firestore admin path"))
		return
	}

	switch {
	case p.isDatabases:
		h.serveDatabasesCollection(w, r, &p)
	case p.isDatabase:
		h.serveDatabaseResource(w, r, &p)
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
		h.listDatabases(w, r, p)
	default:
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
	}
}

// serveDatabaseResource handles a single database: GET/PATCH/DELETE.
func (h *AdminHandler) serveDatabaseResource(w http.ResponseWriter, r *http.Request, p *adminPath) {
	switch r.Method {
	case http.MethodGet:
		h.getDatabase(w, r, p)
	case http.MethodPatch:
		h.patchDatabase(w, r, p)
	case http.MethodDelete:
		h.deleteDatabase(w, r, p)
	default:
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
	}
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
		databaseID = stringField(body, keyName) // fall back to a name segment if present
	}

	cfg, err := databaseConfig(p.project, databaseID, body)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	db, err := h.admin().CreateFirestoreDatabase(r.Context(), cfg)
	writeDatabaseOperation(w, r, db, err)
}

// getDatabase implements FirestoreAdmin.GetDatabase.
func (h *AdminHandler) getDatabase(w http.ResponseWriter, r *http.Request, p *adminPath) {
	db, err := h.admin().GetFirestoreDatabase(r.Context(), p.project, p.database)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, renderDatabase(db))
}

// listDatabases implements FirestoreAdmin.ListDatabases.
func (h *AdminHandler) listDatabases(w http.ResponseWriter, r *http.Request, p *adminPath) {
	dbs, err := h.admin().ListFirestoreDatabases(r.Context(), p.project)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	out := make([]map[string]any, 0, len(dbs))
	for i := range dbs {
		out = append(out, renderDatabase(&dbs[i]))
	}

	writeList(w, "databases", out, "")
}

// writeList answers a list call with items under key. Proto3 JSON leaves an
// empty list and an empty page token out.
func writeList(w http.ResponseWriter, key string, items []map[string]any, next string) {
	out := map[string]any{}
	if len(items) > 0 {
		out[key] = items
	}

	if next != "" {
		out["nextPageToken"] = next
	}

	gcprest.WriteJSON(w, http.StatusOK, out)
}

// writeFilteredList answers a list call with the page that the request's filter,
// pageSize and pageToken select. The filter may only name filterFields.
func writeFilteredList(
	w http.ResponseWriter, r *http.Request, key string, items []map[string]any, filterFields ...string,
) {
	page, next, err := gcplist.AIP(items,
		func(item map[string]any) string { return stringField(item, keyName) },
		func(item map[string]any) map[string]any { return item },
		r.URL.Query(), filterFields...)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writeList(w, key, page, next)
}

// renderAll renders the items of a list, or writes err.
func renderAll[T any](w http.ResponseWriter, items []T, err error, render func(*T) map[string]any) ([]map[string]any, bool) {
	if err != nil {
		gcprest.WriteCErr(w, err)
		return nil, false
	}

	out := make([]map[string]any, 0, len(items))
	for i := range items {
		out = append(out, render(&items[i]))
	}

	return out, true
}

// patchDatabase implements FirestoreAdmin.UpdateDatabase (an LRO). Fields named
// in updateMask (or, absent a mask, every field present in the body) are
// applied; enum values may arrive as strings or ints.
func (h *AdminHandler) patchDatabase(w http.ResponseWriter, r *http.Request, p *adminPath) {
	body, ok := decodeAdminBody(w, r)
	if !ok {
		return
	}

	update, err := databaseUpdate(body, splitMask(r.URL.Query().Get("updateMask")))
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	db, err := h.admin().UpdateFirestoreDatabase(r.Context(), p.project, p.database, update)
	writeDatabaseOperation(w, r, db, err)
}

// deleteDatabase implements FirestoreAdmin.DeleteDatabase (an LRO), whose
// response is the deleted Database.
func (h *AdminHandler) deleteDatabase(w http.ResponseWriter, r *http.Request, p *adminPath) {
	db, err := h.admin().DeleteFirestoreDatabase(r.Context(), p.project, p.database, r.URL.Query().Get("etag"))
	writeDatabaseOperation(w, r, db, err)
}

func writeDatabaseOperation(w http.ResponseWriter, r *http.Request, db *dbdriver.FirestoreDatabase, err error) {
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writeOperation(w, r, renderDatabase(db), typeDatabase)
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

		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, err.Error()))

		return nil, false
	}

	if body == nil {
		body = map[string]any{}
	}

	return body, true
}

// splitMask parses a comma-separated updateMask into a set of JSON names (a
// snake_case path is the same path). An empty mask returns nil, which patch
// treats as "apply every field present in the body".
func splitMask(raw string) map[string]bool {
	var out map[string]bool

	for _, f := range strings.Split(raw, ",") {
		if f = strings.TrimSpace(f); f != "" {
			if out == nil {
				out = map[string]bool{}
			}

			out[jsonName(f)] = true
		}
	}

	return out
}

// jsonName is the lowerCamelCase form of a proto field path.
func jsonName(path string) string {
	words := strings.Split(path, "_")
	for i := 1; i < len(words); i++ {
		if words[i] != "" {
			words[i] = strings.ToUpper(words[i][:1]) + words[i][1:]
		}
	}

	return strings.Join(words, "")
}
