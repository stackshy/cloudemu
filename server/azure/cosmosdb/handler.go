// Package cosmosdb implements the Azure Cosmos DB SQL data-plane REST API
// against a CloudEmu database driver. Real azure-sdk-for-go/sdk/data/azcosmos
// clients configured with a custom endpoint hit this handler the same way
// they hit {account}.documents.azure.com.
//
// Supported operations (parity with AWS DynamoDB):
//
//	Databases:  POST /dbs, GET /dbs, GET /dbs/{db}, DELETE /dbs/{db}
//	Containers: POST /dbs/{db}/colls, GET /dbs/{db}/colls, GET .../{c}, DELETE .../{c}
//	Items:      POST /dbs/{db}/colls/{c}/docs   (also Query with x-ms-documentdb-isquery)
//	            GET .../docs, GET .../docs/{id}
//	            PUT .../docs/{id}, DELETE .../docs/{id}
//
// The generic driver has a flat table namespace with no database-level
// grouping, so the handler models the database layer itself: it tracks which
// databases were created (listable and individually addressable via the {db}
// path segment) and qualifies every container's driver-table name by its
// database, giving each database an isolated container namespace. A container
// in one database is therefore unreachable through another, and deleting a
// database removes the containers it owns.
package cosmosdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	cosmosprov "github.com/stackshy/cloudemu/v2/providers/azure/cosmosdb"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/cosmossql"
)

const (
	contentTypeJSON = "application/json"
	maxBodyBytes    = 5 << 20
	// maxDocumentBytes is Cosmos's maximum item size.
	maxDocumentBytes = 2 << 20
	// idAttr is the Cosmos document id attribute, which also serves as the
	// driver sort key so a document's identity is (partition key, id).
	idAttr = "id"
	// offersPath / offersPathPrefix address the /offers throughput resource.
	offersPath       = "/offers"
	offersPathPrefix = "/offers/"
)

// Handler serves Cosmos DB SQL API requests against a database driver.
type Handler struct {
	db dbdriver.Database

	// meta is the provider's Cosmos resource store: the databases that exist
	// (keyed by their account-qualified identity, see dbNS), provisioned
	// throughput keyed by resource id ("_rid"), container and collection
	// settings, RBAC and scripts. The generic driver has a flat table namespace
	// with no account or database grouping, so the handler records databases
	// there and qualifies every container's driver-table name by its account
	// and database (see qualify). Keeping it in the provider puts it in the
	// snapshot.
	meta *cosmosprov.Meta

	// attrs reads container settings (default TTL, unique keys, indexing
	// policy) through meta and keeps the per-item TTL expiry bookkeeping. See
	// container_attrs.go.
	attrs *attrsStore

	// writeMu serializes item mutations and TTL reaping per container. A create's
	// uniqueness check and its insert must be one uninterruptible step (see
	// keyedMutex), and a lazy TTL sweep must not race a concurrent write.
	writeMu *keyedMutex

	// clock stamps write-time system properties (_ts) and drives container-TTL
	// expiry, sourced from the backing driver when it exposes one (see
	// clockProvider) so a FakeClock injected into the provider drives the wire
	// layer too; a RealClock otherwise.
	clock config.Clock

	// etagSeq backs the rotating document _etag: every write increments it, so a
	// document's etag changes on each mutation and an If-Match precondition can
	// actually detect a stale write.
	etagSeq atomic.Uint64
}

// clockProvider is the optional capability a backing driver exposes to share its
// injected clock with the wire layer, so a FakeClock set on the provider drives
// container-TTL expiry and write-time timestamps here too. The Azure cosmos
// provider implements it; drivers that don't fall back to a RealClock.
type clockProvider interface {
	Clock() config.Clock
}

// metaProvider is the optional capability the Azure cosmos provider exposes to
// share its Cosmos resource store. Other drivers get a private store.
type metaProvider interface {
	Meta() *cosmosprov.Meta
}

// New returns a Cosmos handler backed by db.
func New(db dbdriver.Database) *Handler {
	clock := config.Clock(config.RealClock{})
	if cp, ok := db.(clockProvider); ok && cp.Clock() != nil {
		clock = cp.Clock()
	}

	meta := cosmosprov.NewMeta(clock)
	if mp, ok := db.(metaProvider); ok && mp.Meta() != nil {
		meta = mp.Meta()
	}

	return &Handler{
		db:      db,
		meta:    meta,
		attrs:   newAttrsStore(clock, meta),
		writeMu: newKeyedMutex(),
		clock:   clock,
	}
}

// nsPrefix returns the driver-table namespace prefix for an account. The
// default account (empty name, the legacy single-account and official-emulator
// "https://host:port/" usage) has no prefix, so its tables keep the historical
// "{db}/{coll}" names; a named account (addressed via the
// {account}.documents.azure.com host, modeled here as a leading /{account} path
// segment) prefixes every table with "{account}/", giving each ARM-created
// account an isolated namespace.
func nsPrefix(account string) string {
	if account == "" {
		return ""
	}

	return account + "/"
}

// qualify maps an (account, database, container) triple onto the flat driver
// table name that backs it. Account names and Cosmos ids cannot contain '/', so
// "{account}/{db}/{coll}" is an unambiguous, collision-free key: a container is
// reachable only through its own account and database, and an account's or
// database's tables can be found by prefix.
func qualify(account, db, coll string) string {
	return nsPrefix(account) + db + "/" + coll
}

// dbNS is the account-qualified database identity: the databases-set key, the
// database's shared-throughput offer key, and the prefix under which
// deleteDatabase reaps the database's container tables.
func dbNS(account, db string) string {
	return nsPrefix(account) + db
}

// databaseExists reports whether database db has been created in account.
func (h *Handler) databaseExists(account, db string) bool {
	return h.meta.DatabaseExists(dbNS(account, db))
}

// registerDatabase records that database (account, db) exists, returning false
// when it already did, which the data-plane create maps to a 409. The ARM
// control plane creates or replaces through Meta.PutDatabase instead. Both
// planes share this one databases set, so a database created through either is
// visible to the other.
func (h *Handler) registerDatabase(account, db string) bool {
	return h.meta.RegisterDatabase(dbNS(account, db))
}

// tsOf renders a stored write time as a _ts; 0, which the wire shapes omit,
// when none is stored.
func tsOf(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}

	return t.Unix()
}

// cascadeDeleteDatabase removes database (account, db) and every container
// table, offer and TTL/attrs entry beneath it, mirroring real Cosmos's
// database-delete cascade. Because the driver namespace is flat and keyed by
// qualify(account, db, coll), the database's containers are exactly the tables
// whose name starts with the account-qualified "{ns}/" prefix. Returns NotFound
// when the database doesn't exist. Shared by the data-plane DELETE /dbs/{db} and
// the ARM BeginDeleteSQLDatabase so both tear a database down identically.
func (h *Handler) cascadeDeleteDatabase(ctx context.Context, account, db string) error {
	if !h.databaseExists(account, db) {
		return cerrors.New(cerrors.NotFound, "database not found")
	}

	tables, err := h.db.ListTables(ctx)
	if err != nil {
		return err
	}

	ns := dbNS(account, db)
	prefix := ns + "/"

	for _, t := range tables {
		if !strings.HasPrefix(t, prefix) {
			continue
		}

		if derr := h.db.DeleteTable(ctx, t); derr != nil {
			return derr
		}

		h.dropContainer(t)
	}

	// Forget the database and its own shared-throughput offer, if any.
	h.meta.DeleteDatabase(ns)

	return nil
}

// dropContainer forgets everything recorded beside a container's table: its
// settings, offer, scripts and per-item TTL bookkeeping.
func (h *Handler) dropContainer(table string) {
	h.meta.DeleteContainer(table)
	h.attrs.delete(table)
}

// splitAccount separates an optional leading /{account} segment from the Cosmos
// resource path. The real azcosmos SDK derives the account from the
// {account}.documents.azure.com host; the emulator collapses every account onto
// one listener, so the ARM control plane hands clients a documentEndpoint whose
// path carries the account ("https://host/{account}/"), and the SDK preserves
// that prefix on every data-plane request (on failover it swaps only the Host).
// A request with no such prefix ("/dbs/...", "/offers", "/") targets the default
// account, keeping single-account and official-emulator usage working. The
// returned rest is the remaining path with the account segment removed ("/" for
// a bare account probe).
//
// The leading segment is peeled as an account ONLY when it names a Cosmos
// databaseAccount actually registered through the shared ARM control plane
// (isAccount). Any other first segment ("dbs"/"offers" of the default account,
// or a blob container/virtual-directory prefix when blob and cosmos share one
// listener) is left unpeeled so Matches declines it and the request falls
// through to the blob handler. This keeps an account literally named "dbs" or
// "offers" reachable while never stealing a blob path.
//
// With no account path prefix, a request on the real account host
// ({account}.documents.azure.com, or the regional {account}-{region} form)
// resolves to that account, so a client pointed at the real endpoint through
// DNS or a hosts entry reaches the databases and containers the ARM control
// plane created for it.
func (h *Handler) splitAccount(host, p string) (account, rest string) {
	trimmed := strings.Trim(p, "/")
	if trimmed == "" {
		return h.hostAccount(host), "/"
	}

	first := trimmed
	if i := strings.IndexByte(trimmed, '/'); i >= 0 {
		first = trimmed[:i]
	}

	if !h.isAccount(first) {
		return h.hostAccount(host), p
	}

	rest = strings.TrimPrefix(p, "/"+first)
	if rest == "" {
		rest = "/"
	}

	return first, rest
}

// cosmosHostSuffixes are the Cosmos DB data-plane DNS suffixes across the
// public, China and US Gov clouds.
//
//nolint:gochecknoglobals // read-only lookup table, not mutable state
var cosmosHostSuffixes = []string{".documents.azure.com", ".documents.azure.cn", ".documents.azure.us"}

// hostAccount returns the registered account a Cosmos account host names, or
// "" (the default account) when host is not a Cosmos host or names no
// registered account. A trailing :port is ignored.
func (h *Handler) hostAccount(host string) string {
	host, _, _ = strings.Cut(strings.ToLower(host), ":")

	for _, suffix := range cosmosHostSuffixes {
		label, found := strings.CutSuffix(host, suffix)
		if !found || label == "" || strings.Contains(label, ".") {
			continue
		}

		if h.isAccount(label) {
			return label
		}

		// Regional endpoint: {account}-{region}.documents.azure.com.
		if i := strings.LastIndexByte(label, '-'); i > 0 && h.isAccount(label[:i]) {
			return label[:i]
		}
	}

	return ""
}

// accountLister is the optional capability the shared database driver exposes to
// enumerate the Cosmos databaseAccounts registered through the ARM control
// plane (providers/azure/cosmosdb implements it; DynamoDB/Firestore don't).
type accountLister interface {
	AccountTables() []string
}

// isAccount reports whether name is a registered Cosmos databaseAccount. The
// data-plane handler shares the very driver the account control plane writes to,
// so it can distinguish a real account prefix from an unrelated leading segment
// (a blob container, a default-account "dbs"/"offers") and only peel the former.
func (h *Handler) isAccount(name string) bool {
	if name == "" {
		return false
	}

	lister, ok := h.db.(accountLister)
	if !ok {
		return false
	}

	for _, a := range lister.AccountTables() {
		if a == name {
			return true
		}
	}

	return false
}

// unknownAccount returns the account name a Cosmos data-plane request
// addresses through its leading /{account} segment when no such account is
// registered, and "" otherwise. Only a request signed with the Cosmos auth
// scheme counts, so blob paths that merely look similar are never claimed.
func (h *Handler) unknownAccount(r *http.Request) string {
	if !isCosmosAuth(r.Header.Get("Authorization")) {
		return ""
	}

	segs := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if segs[0] == "" || segs[0] == segDBs || segs[0] == segOffers || h.isAccount(segs[0]) {
		return ""
	}

	if len(segs) == 1 || segs[1] == segDBs || segs[1] == segOffers {
		return segs[0]
	}

	return ""
}

// isCosmosAuth reports whether an Authorization header uses the Cosmos token
// format ("type=master|resource|aad&ver=1.0&sig=...", usually URL-encoded),
// which no Storage client sends.
func isCosmosAuth(auth string) bool {
	if decoded, err := url.QueryUnescape(auth); err == nil {
		auth = decoded
	}

	auth = strings.ToLower(auth)

	return strings.HasPrefix(auth, "type=master&") || strings.HasPrefix(auth, "type=resource&") ||
		strings.HasPrefix(auth, "type=aad&")
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims returns true for the Cosmos data plane URLs we serve: the account
// root probe (GET / or GET /{account}), the /dbs/... resource tree, and the
// /offers throughput resource, each optionally under a /{account} prefix.
func (h *Handler) claims(r *http.Request) bool {
	// A storage account host is never a Cosmos request, so a blob container
	// named "dbs" stays with the storage handlers.
	if azurearm.IsStorageHost(r.Host) {
		return false
	}

	if h.unknownAccount(r) != "" {
		return true
	}

	account, rest := h.splitAccount(r.Host, r.URL.Path)

	// A bare "/{account}" carrying a query string is more likely a blob
	// container/root operation than a Cosmos account probe (which carries none),
	// so decline it and let the blob handler, registered after this one, serve it.
	if account != "" && rest == "/" && r.URL.RawQuery != "" {
		return false
	}

	// A root request carrying comp= or restype= is a Storage account-level call
	// (list queues or containers, service properties, account information,
	// find blobs by tags), not a Cosmos account probe (which carries no query).
	// Decline it so the Queue, Table and Blob handlers, registered after this
	// one, serve it.
	if q := r.URL.Query(); rest == "/" && (q.Has("comp") || q.Has("restype")) {
		return false
	}

	return isServedPath(rest)
}

// isServedPath reports whether rest, the path after any account prefix, is
// the account root, the /dbs tree or the /offers resource.
func isServedPath(rest string) bool {
	return rest == "/" || rest == "/dbs" || strings.HasPrefix(rest, "/dbs/") ||
		rest == offersPath || strings.HasPrefix(rest, offersPathPrefix)
}

// Routes declares the Cosmos DB data plane. A path's first segment is an
// account or a resource name depending on the accounts that exist, which
// shows only in stored state, so the data plane is a group the router asks.
func (h *Handler) Routes() []server.Route {
	return []server.Route{{Service: armProvider, Group: dataPlaneGroup, Owns: azurearm.OffStorageHost, Probe: h.claims}}
}

// dataPlaneGroup is the route group of the Cosmos DB data plane.
const dataPlaneGroup = "azure-cosmos-data-plane"

// ServeHTTP routes the request based on URL path shape, after peeling off the
// optional /{account} prefix that scopes the data plane to one account.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if name := h.unknownAccount(r); name != "" {
		writeError(w, http.StatusNotFound, "NotFound", "The database account '"+name+"' does not exist.")
		return
	}

	account, rest := h.splitAccount(r.Host, r.URL.Path)

	if rest == "/" {
		h.accountProperties(w, r)
		return
	}

	if rest == offersPath || strings.HasPrefix(rest, offersPathPrefix) {
		h.serveOffers(w, r, rest)
		return
	}

	parts := strings.Split(strings.Trim(rest, "/"), "/")

	switch len(parts) {
	case 1:
		// /dbs
		h.databaseCollection(w, r, account)
	case pathDBOnly:
		// /dbs/{db}
		h.databaseResource(w, r, account, parts[1])
	case pathColls:
		// /dbs/{db}/colls
		h.containerCollection(w, r, account, parts[1])
	case pathContainerOrDocsCol:
		// /dbs/{db}/colls/{coll}
		h.containerResource(w, r, account, parts[1], parts[3])
	case pathDocsCol, pathDocResource:
		// /dbs/{db}/colls/{coll}/{docs|sprocs|triggers|udfs}[/{id}]
		h.serveContainerChild(w, r, account, parts)
	default:
		writeError(w, http.StatusNotFound, "NotFound", "unsupported Cosmos path")
	}
}

// serveContainerChild routes the resources under a container: documents and
// the three script families. Any other segment is not a Cosmos resource.
func (h *Handler) serveContainerChild(w http.ResponseWriter, r *http.Request, account string, parts []string) {
	db, coll, seg := parts[1], parts[3], parts[4]

	id := ""
	if len(parts) == pathDocResource {
		id = parts[5]
	}

	if seg == "docs" {
		if id == "" {
			h.documentCollection(w, r, account, db, coll)
		} else {
			h.documentResource(w, r, account, db, coll, id)
		}

		return
	}

	if _, ok := scriptFamilyFor(seg); ok {
		h.serveScripts(w, r, qualify(account, db, coll), seg, id)
		return
	}

	writeError(w, http.StatusNotFound, "NotFound", "unsupported Cosmos path")
}

// Path-segment counts. Defined as constants so it's easy to reason about
// nested resource depth without magic numbers.
const (
	pathDBOnly             = 2 // /dbs/{db}
	pathColls              = 3 // /dbs/{db}/colls
	pathContainerOrDocsCol = 4 // /dbs/{db}/colls/{coll}
	pathDocsCol            = 5 // /dbs/{db}/colls/{coll}/docs
	pathDocResource        = 6 // /dbs/{db}/colls/{coll}/docs/{id}
)

// accountProperties answers the account-root probe the Cosmos SDK fires on
// first use. The response shape mimics a global database-account record;
// real Cosmos returns regions, consistency settings, etc.
func (*Handler) accountProperties(w http.ResponseWriter, r *http.Request) {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}

	endpoint := scheme + "://" + r.Host + "/"

	props := map[string]any{
		idAttr:                         "cloudemu",
		"_rid":                         "cloudemu",
		"_self":                        "",
		"_etag":                        `"cloudemu"`,
		"_dbs":                         "//dbs/",
		"writableLocations":            []map[string]any{{"name": "Primary", "databaseAccountEndpoint": endpoint}},
		"readableLocations":            []map[string]any{{"name": "Primary", "databaseAccountEndpoint": endpoint}},
		"enableMultipleWriteLocations": false,
		"userConsistencyPolicy": map[string]any{
			"defaultConsistencyLevel": "Session",
		},
		"systemReplicationPolicy": map[string]any{
			"minReplicaSetSize":     1,
			"maxReplicasetSize":     4,
			"asyncReplication":      false,
			"replicaRestoreTimeout": 600,
		},
		"userReplicationPolicy": map[string]any{
			"minReplicaSetSize":     1,
			"maxReplicasetSize":     4,
			"asyncReplication":      false,
			"replicaRestoreTimeout": 600,
		},
		"addresses":             "//addresses/",
		"userResourceGroupName": "",
	}

	writeJSON(w, http.StatusOK, props)
}

func (h *Handler) databaseCollection(w http.ResponseWriter, r *http.Request, account string) {
	switch r.Method {
	case http.MethodPost:
		// Cosmos overloads POST /dbs: a create (JSON body with an id) or, when the
		// isquery flag is set, a query the SDK's database pager fires. Drain the
		// query body but ignore its predicate: we list all databases.
		if isQuery(r) {
			_, _ = decodeQueryBody(w, r)
			h.writeDatabaseList(w, account)

			return
		}

		h.createDatabase(w, r, account)
	case http.MethodGet:
		h.writeDatabaseList(w, account)
	default:
		writeError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

func (h *Handler) createDatabase(w http.ResponseWriter, r *http.Request, account string) {
	var body struct {
		ID string `json:"id"`
	}

	if !decodeJSON(w, r, &body) {
		return
	}

	if body.ID == "" {
		writeError(w, http.StatusBadRequest, "BadRequest", "database id required")
		return
	}

	if !validResourceID(body.ID) {
		writeError(w, http.StatusBadRequest, "BadRequest", invalidResourceIDMessage)
		return
	}

	key := dbNS(account, body.ID)

	if !h.registerDatabase(account, body.ID) {
		writeError(w, http.StatusConflict, "Conflict",
			"Database with specified id already exists.")

		return
	}

	// A database created with ThroughputProperties (shared, database-level
	// provisioned throughput) gets its own offer under its dbNS key, whose
	// resourceRID is the _rid makeDatabaseResource assigns it, so
	// ReadThroughput round-trips without a container ever having been created.
	h.recordOffer(key, r)

	writeJSON(w, http.StatusCreated, h.makeDatabaseResource(account, body.ID))
}

func (h *Handler) writeDatabaseList(w http.ResponseWriter, account string) {
	names := databasesInAccount(h, account)

	list := databasesList{RID: "cloudemu", Databases: make([]databaseResource, 0, len(names))}
	for _, name := range names {
		list.Databases = append(list.Databases, h.makeDatabaseResource(account, name))
	}

	list.Count = len(list.Databases)
	writeJSON(w, http.StatusOK, list)
}

// accountDBName reports whether databases-set key belongs to account and, if so,
// returns the bare database id. A named account owns keys "{account}/{db}"; the
// default account owns keys "{db}" that carry no further '/'.
func accountDBName(key, account string) (string, bool) {
	if account == "" {
		if strings.ContainsRune(key, '/') {
			return "", false
		}

		return key, true
	}

	return strings.CutPrefix(key, account+"/")
}

func (h *Handler) databaseResource(w http.ResponseWriter, r *http.Request, account, db string) {
	switch r.Method {
	case http.MethodGet:
		if !h.databaseExists(account, db) {
			writeError(w, http.StatusNotFound, "NotFound", "database not found")
			return
		}

		writeJSON(w, http.StatusOK, h.makeDatabaseResource(account, db))
	case http.MethodDelete:
		h.deleteDatabase(w, r, account, db)
	default:
		writeError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

// deleteDatabase removes a database and every container inside it, via the
// shared cascadeDeleteDatabase helper (also used by the ARM control plane).
func (h *Handler) deleteDatabase(w http.ResponseWriter, r *http.Request, account, db string) {
	if err := h.cascadeDeleteDatabase(r.Context(), account, db); err != nil {
		writeErr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// accountPurger is the optional driver capability that tears down a Cosmos
// databaseAccount's driver footprint (its own table, every "{account}/…"
// container table, and its discovery attributes) in one step. The Azure cosmos
// provider implements it; DynamoDB/Firestore don't.
type accountPurger interface {
	PurgeAccount(account string)
}

// PurgeAccount removes every trace of a Cosmos databaseAccount: the data-plane
// wire state this handler tracks (the account's databases set, their
// shared-throughput offers, and every container's offer + TTL/attrs
// bookkeeping) and, via the driver, the account's own table, its container
// tables and its discovery attributes. The account control plane calls this on
// DELETE so a deleted account stops listing (no ghost) and a same-name recreate
// starts from an empty namespace. It is idempotent: purging an unknown account
// is a no-op.
func (h *Handler) PurgeAccount(ctx context.Context, account string) {
	// Guard against an empty account: nsPrefix("")=="" makes HasPrefix always
	// true, so an empty account would match and reap every container's
	// bookkeeping (and, via the driver, every table): a match-all data-loss
	// footgun. Purging the empty/default account is a no-op.
	if account == "" {
		return
	}

	// Reap the TTL bookkeeping for every container table in the account's
	// namespace before the driver drops the tables underneath us.
	prefix := nsPrefix(account)

	if tables, err := h.db.ListTables(ctx); err == nil {
		for _, t := range tables {
			if strings.HasPrefix(t, prefix) {
				h.attrs.delete(t)
			}
		}
	}

	// Drop the account's databases, container settings, offers, scripts and
	// RBAC records in one step.
	h.meta.PurgeAccount(account)

	// Tear down the driver namespace in one step: the account's own table, its
	// "{account}/…" container tables, and its discovery attributes.
	if p, ok := h.db.(accountPurger); ok {
		p.PurgeAccount(account)
		return
	}

	_ = h.db.DeleteTable(ctx, account)
}

func (h *Handler) containerCollection(w http.ResponseWriter, r *http.Request, account, db string) {
	switch r.Method {
	case http.MethodPost:
		h.createContainer(w, r, account, db)
	case http.MethodGet:
		h.listContainers(w, r, account, db)
	default:
		writeError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

func (h *Handler) createContainer(w http.ResponseWriter, r *http.Request, account, db string) {
	if !h.databaseExists(account, db) {
		writeError(w, http.StatusNotFound, "NotFound", "database not found")
		return
	}

	var body containerResource

	if !decodeJSON(w, r, &body) {
		return
	}

	if body.ID == "" {
		writeError(w, http.StatusBadRequest, "BadRequest", "container id required")
		return
	}

	if !validResourceID(body.ID) {
		writeError(w, http.StatusBadRequest, "BadRequest", invalidResourceIDMessage)
		return
	}

	pkAttr := partitionKeyAttribute(body.PartitionKey)

	cfg := dbdriver.TableConfig{
		Name:         qualify(account, db, body.ID),
		PartitionKey: pkAttr,
	}

	// Cosmos identifies a document by (partition-key value, id). The generic
	// driver keys an item by PartitionKey (+ SortKey), so we map the document id
	// onto the sort key to get that composite identity. When the partition key
	// path is /id the two coincide, so no sort key is needed.
	if pkAttr != idAttr {
		cfg.SortKey = idAttr
	}

	if err := h.db.CreateTable(r.Context(), cfg); err != nil {
		writeErr(w, err)
		return
	}

	table := qualify(account, db, body.ID)
	h.recordOffer(table, r)
	h.attrs.set(table, body.DefaultTTL, body.UniqueKeyPolicy, body.IndexingPolicy)

	writeJSON(w, http.StatusCreated,
		h.makeContainerResource(account, db, body.ID, body.PartitionKey, body.DefaultTTL, body.UniqueKeyPolicy, body.IndexingPolicy))
}

func (h *Handler) listContainers(w http.ResponseWriter, r *http.Request, account, db string) {
	if !h.databaseExists(account, db) {
		writeError(w, http.StatusNotFound, "NotFound", "database not found")
		return
	}

	tables, err := h.db.ListTables(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	out := containersList{RID: "cloudemu"}
	prefix := dbNS(account, db) + "/"

	for _, t := range tables {
		if !strings.HasPrefix(t, prefix) {
			continue
		}

		coll := strings.TrimPrefix(t, prefix)

		cfg, derr := h.db.DescribeTable(r.Context(), t)
		pk := defaultPartitionKey()

		if derr == nil && cfg != nil && cfg.PartitionKey != "" {
			pk = &partitionKeyDef{Paths: []string{"/" + cfg.PartitionKey}, Kind: "Hash"}
		}

		attrs := h.attrs.get(t)
		out.DocumentCollections = append(out.DocumentCollections,
			h.makeContainerResource(account, db, coll, pk, attrs.defaultTTL,
				uniqueKeyPolicyFromDef(attrs.uniqueKeys), attrs.indexingPolicy))
	}

	out.Count = len(out.DocumentCollections)

	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) containerResource(w http.ResponseWriter, r *http.Request, account, db, coll string) {
	table := qualify(account, db, coll)

	switch r.Method {
	case http.MethodGet:
		cfg, err := h.db.DescribeTable(r.Context(), table)
		if err != nil {
			writeErr(w, err)
			return
		}

		pk := defaultPartitionKey()
		if cfg.PartitionKey != "" {
			pk = &partitionKeyDef{Paths: []string{"/" + cfg.PartitionKey}, Kind: "Hash"}
		}

		attrs := h.attrs.get(table)
		writeJSON(w, http.StatusOK,
			h.makeContainerResource(account, db, coll, pk, attrs.defaultTTL,
				uniqueKeyPolicyFromDef(attrs.uniqueKeys), attrs.indexingPolicy))
	case http.MethodDelete:
		if err := h.db.DeleteTable(r.Context(), table); err != nil {
			writeErr(w, err)
			return
		}

		h.dropContainer(table)
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

func (h *Handler) documentCollection(w http.ResponseWriter, r *http.Request, account, db, coll string) {
	table := qualify(account, db, coll)

	switch r.Method {
	case http.MethodPost:
		// Cosmos overloads POST /docs for both create and query depending on
		// the x-ms-documentdb-isquery header.
		if isQuery(r) {
			h.queryDocuments(w, r, table)
			return
		}

		h.createDocument(w, r, table)
	case http.MethodGet:
		h.listDocuments(w, r, table)
	default:
		writeError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

func (h *Handler) createDocument(w http.ResponseWriter, r *http.Request, coll string) {
	item, ok := decodeDocument(w, r)
	if !ok {
		return
	}

	if _, exists := item[idAttr]; !exists {
		writeError(w, http.StatusBadRequest, "BadRequest", "item must contain an id field")
		return
	}

	cfg, err := h.db.DescribeTable(r.Context(), coll)
	if err != nil {
		writeErr(w, err)
		return
	}

	if partitionKeyMismatch(r, cfg, item) {
		writeError(w, http.StatusBadRequest, "BadRequest",
			"PartitionKey extracted from document doesn't match the one specified in the header")

		return
	}

	etag, created, err := h.insertDocument(r.Context(), coll, cfg, item, isUpsert(r))
	if err != nil {
		writeErr(w, err)
		return
	}

	h.addSystemProps(item, newDocLocation(coll, cfg))
	w.Header().Set("ETag", etag)

	// An upsert that replaced an existing document answers 200; a create (or an
	// upsert that created) answers 201.
	status := http.StatusCreated
	if !created {
		status = http.StatusOK
	}

	writeJSON(w, status, item)
}

// insertDocument performs the duplicate-id check, unique-key check and PutItem
// as one atomic step under the container's write lock, so two concurrent
// creates carrying the same (partition, unique-key value) cannot both pass the
// checks and both insert. On upsert the duplicate-id check is skipped (create
// becomes create-or-replace). Conflicts are returned as AlreadyExists so the
// wire layer maps them to a 409. created reports whether no document with the
// same identity existed before.
func (h *Handler) insertDocument(
	ctx context.Context, coll string, cfg *dbdriver.TableConfig, item map[string]any, upsert bool,
) (etag string, created bool, err error) {
	unlock := h.writeMu.lock(coll)
	defer unlock()

	exists := h.documentExists(ctx, coll, cfg, item)

	// A plain create (not an upsert) must fail if a document with the same
	// (partition key, id) already exists, matching real Cosmos's 409 Conflict.
	if !upsert && exists {
		return "", false, cerrors.New(cerrors.AlreadyExists, "Resource with specified id or name already exists.")
	}

	if err := h.checkUniqueKeys(ctx, coll, cfg, item); err != nil {
		return "", false, err
	}

	etag = h.stampWrite(item)

	if err := h.db.PutItem(ctx, coll, item); err != nil {
		return "", false, err
	}

	h.attrs.recordWrite(coll, cfg, item)

	return etag, !exists, nil
}

// replaceDocument overwrites a document and refreshes its TTL bookkeeping under
// the container's write lock, so a concurrent TTL reap cannot delete the item
// between the write and the expiry update.
func (h *Handler) replaceDocument(
	ctx context.Context, coll string, cfg *dbdriver.TableConfig, item map[string]any, ifMatch string,
) (string, error) {
	unlock := h.writeMu.lock(coll)
	defer unlock()

	// A replace targets a document that already exists: real Cosmos returns 404
	// for a replace of a missing id (creation is the upsert path). The existence
	// check runs under the write lock already held, so the check and the PutItem
	// stay atomic and no new race is introduced.
	existing, err := h.db.GetItem(ctx, coll, docKey(cfg, item))
	if err != nil {
		return "", cerrors.New(cerrors.NotFound, "Entity with the specified id does not exist in the system.")
	}

	// Optimistic concurrency: a stale/mismatched If-Match is a 412 before any
	// mutation, so the caller's overwrite is rejected rather than clobbering a
	// newer write.
	if cerr := checkIfMatch(ifMatch, existing); cerr != nil {
		return "", cerr
	}

	if uerr := h.checkUniqueKeys(ctx, coll, cfg, item); uerr != nil {
		return "", uerr
	}

	etag := h.stampWrite(item)

	if perr := h.db.PutItem(ctx, coll, item); perr != nil {
		return "", perr
	}

	h.attrs.recordWrite(coll, cfg, item)

	return etag, nil
}

// deleteDocument removes a document and its TTL bookkeeping under the
// container's write lock, keeping the delete and forget serialized against
// creates, replaces and TTL reaps. A delete of a missing (id, partition key) is
// a 404 (real Cosmos), and a stale If-Match precondition is a 412; both checked
// under the same lock so they stay atomic with the delete.
func (h *Handler) deleteDocument(
	ctx context.Context, coll string, cfg *dbdriver.TableConfig, keyMap map[string]any, ifMatch string,
) error {
	unlock := h.writeMu.lock(coll)
	defer unlock()

	existing, err := h.db.GetItem(ctx, coll, keyMap)
	if err != nil {
		return cerrors.New(cerrors.NotFound, "Entity with the specified id does not exist in the system.")
	}

	if cerr := checkIfMatch(ifMatch, existing); cerr != nil {
		return cerr
	}

	if derr := h.db.DeleteItem(ctx, coll, keyMap); derr != nil {
		return derr
	}

	h.attrs.forget(coll, cfg, keyMap)

	return nil
}

// documentExists reports whether a document with item's (partition key, id)
// identity is already stored in coll.
func (h *Handler) documentExists(
	ctx context.Context, coll string, cfg *dbdriver.TableConfig, item map[string]any,
) bool {
	_, err := h.db.GetItem(ctx, coll, docKey(cfg, item))

	return err == nil
}

// docKey builds the (partition key, id) lookup key for item.
func docKey(cfg *dbdriver.TableConfig, item map[string]any) map[string]any {
	key := map[string]any{idAttr: item[idAttr]}
	if cfg != nil && cfg.PartitionKey != "" && cfg.PartitionKey != idAttr {
		key[cfg.PartitionKey] = item[cfg.PartitionKey]
	}

	return key
}

// newETag returns a fresh, rotating entity tag. Each call yields a distinct
// quoted token, so every write changes the document's _etag the way real Cosmos
// rotates it on mutation, giving optimistic-concurrency preconditions something
// to detect.
func (h *Handler) newETag() string {
	return `"` + strconv.FormatUint(h.etagSeq.Add(1), 10) + `"`
}

// stampWrite records the write-time system properties on item: a fresh rotating
// _etag and the write timestamp _ts (from the injected clock, so both are
// deterministic under a FakeClock). It returns the etag so the caller can echo
// it in the ETag response header. Called on every create/replace/upsert so the
// stored document, and later reads of it, reflect the last write, not the read.
func (h *Handler) stampWrite(item map[string]any) string {
	etag := h.newETag()
	item["_etag"] = etag
	item["_ts"] = h.clock.Now().Unix()

	return etag
}

// checkIfMatch enforces an If-Match precondition against the stored document.
// An empty header means no precondition; "*" matches any existing document;
// otherwise the header must equal the document's current _etag, else real Cosmos
// returns 412 PreconditionFailed (mapped from FailedPrecondition in writeErr).
func checkIfMatch(ifMatch string, existing map[string]any) error {
	if ifMatch == "" || ifMatch == "*" {
		return nil
	}

	cur, _ := existing["_etag"].(string)
	if ifMatch != cur {
		return cerrors.New(cerrors.FailedPrecondition, "One of the specified pre-condition is not met.")
	}

	return nil
}

// readDocument serves the GET case of documentResource: a point read that
// also enforces per-item TTL, lazily reaping an expired document the same way
// a real Cosmos TTL background sweep would already have removed it.
func (h *Handler) readDocument(w http.ResponseWriter, r *http.Request, coll string, cfg *dbdriver.TableConfig, keyMap map[string]any) {
	item, expired, err := h.pointRead(r.Context(), coll, cfg, keyMap)
	if err != nil {
		writeErr(w, err)
		return
	}

	if expired {
		writeError(w, http.StatusNotFound, "NotFound", "item not found")
		return
	}

	h.addSystemProps(item, newDocLocation(coll, cfg))

	if etag, ok := item["_etag"].(string); ok {
		w.Header().Set("ETag", etag)
	}

	writeJSON(w, http.StatusOK, item)
}

// pointRead fetches a document and, when its TTL has elapsed, reaps it under the
// container's write lock (reporting expired=true) so the read-time expiry check
// and the delete are atomic against a concurrent create/replace.
func (h *Handler) pointRead(
	ctx context.Context, coll string, cfg *dbdriver.TableConfig, keyMap map[string]any,
) (item map[string]any, expired bool, err error) {
	unlock := h.writeMu.lock(coll)
	defer unlock()

	item, err = h.db.GetItem(ctx, coll, keyMap)
	if err != nil {
		return nil, false, err
	}

	if h.attrs.expired(coll, cfg, item) {
		h.reapExpired(ctx, coll, cfg, item)
		return nil, true, nil
	}

	return item, false, nil
}

// dropExpired filters out items whose TTL has elapsed AND reaps them from the
// store (deleting the document and forgetting its TTL bookkeeping), matching a
// real Cosmos TTL background sweep, which does not merely hide expired items but
// removes them. Reaping runs under the container's write lock so a document a
// concurrent create/replace just wrote is never mistaken for the expired one
// and deleted.
func (h *Handler) dropExpired(ctx context.Context, coll string, items []map[string]any) []map[string]any {
	cfg, err := h.db.DescribeTable(ctx, coll)
	if err != nil || cfg == nil {
		return items
	}

	unlock := h.writeMu.lock(coll)
	defer unlock()

	out := make([]map[string]any, 0, len(items))

	for _, it := range items {
		if h.attrs.expired(coll, cfg, it) {
			h.reapExpired(ctx, coll, cfg, it)
			continue
		}

		out = append(out, it)
	}

	return out
}

// reapExpired deletes an expired document from the store and forgets its TTL
// bookkeeping. The caller must already hold the container's write lock.
func (h *Handler) reapExpired(ctx context.Context, coll string, cfg *dbdriver.TableConfig, item map[string]any) {
	key := map[string]any{idAttr: item[idAttr]}
	if cfg.PartitionKey != "" && cfg.PartitionKey != idAttr {
		key[cfg.PartitionKey] = item[cfg.PartitionKey]
	}

	_ = h.db.DeleteItem(ctx, coll, key)
	h.attrs.forget(coll, cfg, item)
}

func (h *Handler) listDocuments(w http.ResponseWriter, r *http.Request, coll string) {
	// Same paging contract as the query path: x-ms-max-item-count is the
	// page size, x-ms-continuation round-trips the driver page token.
	limit := 100

	if v := r.Header.Get("X-Ms-Max-Item-Count"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}

	result, err := h.db.Scan(r.Context(), dbdriver.ScanInput{
		Table:     coll,
		Limit:     limit,
		PageToken: r.Header.Get("X-Ms-Continuation"),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	items := h.dropExpired(r.Context(), coll, result.Items)
	cfg, _ := h.db.DescribeTable(r.Context(), coll)
	loc := newDocLocation(coll, cfg)

	docs := make([]any, 0, len(items))

	for i := range items {
		h.addSystemProps(items[i], loc)
		docs = append(docs, items[i])
	}

	if result.NextPageToken != "" {
		w.Header().Set("X-Ms-Continuation", result.NextPageToken)
	}

	writeJSON(w, http.StatusOK, documentsList{
		RID:       "cloudemu",
		Documents: docs,
		Count:     len(docs),
	})
}

func (h *Handler) queryDocuments(w http.ResponseWriter, r *http.Request, coll string) {
	body, ok := decodeQueryBody(w, r)
	if !ok {
		return
	}

	stmt, perr := cosmossql.Parse(body.Query, body.paramMap())
	if perr != nil {
		writeErr(w, perr)
		return
	}

	cfg, derr := h.db.DescribeTable(r.Context(), coll)
	if derr != nil {
		writeErr(w, derr)
		return
	}

	// Fetch the whole container and evaluate the query here with full fidelity.
	result, err := h.db.Scan(r.Context(), dbdriver.ScanInput{Table: coll, Limit: allResults})
	if err != nil {
		writeErr(w, err)
		return
	}

	items := h.dropExpired(r.Context(), coll, result.Items)
	items = scopeToPartition(r, cfg, items)

	loc := newDocLocation(coll, cfg)
	for _, it := range items {
		h.addSystemProps(it, loc)
	}

	matched, ferr := cosmosFilter(items, stmt.Where)
	if ferr != nil {
		writeErr(w, ferr)
		return
	}

	docs := shapeCosmos(matched, stmt)

	// Page the logical result set with the x-ms-continuation offset contract.
	page, next := pageDocs(docs, continuationOffset(r.Header.Get("X-Ms-Continuation")), maxItemCount(r))
	if next > 0 {
		w.Header().Set("X-Ms-Continuation", strconv.Itoa(next))
	}

	writeJSON(w, http.StatusOK, documentsList{RID: "cloudemu", Documents: page, Count: len(page)})
}

func (h *Handler) documentResource(w http.ResponseWriter, r *http.Request, account, db, coll, id string) {
	coll = qualify(account, db, coll)

	cfg, derr := h.db.DescribeTable(r.Context(), coll)
	if derr != nil {
		writeErr(w, derr)
		return
	}

	pk := docPartitionKey(r)
	keyMap := buildKey(cfg.PartitionKey, pk, id)

	switch r.Method {
	case http.MethodGet:
		h.readDocument(w, r, coll, cfg, keyMap)
	case http.MethodPut:
		// Replace document.
		item, ok := decodeDocument(w, r)
		if !ok {
			return
		}

		if _, exists := item[idAttr]; !exists {
			item[idAttr] = id
		}

		// The partition key is immutable: a replace whose body carries a
		// different partition-key value than the one addressed by the request
		// would land the document under a new partition and orphan the
		// original. Real Cosmos rejects the mutation with 400 rather than
		// writing the duplicate.
		if partitionKeyMutated(cfg, pk, item) {
			writeErr(w, cerrors.New(cerrors.InvalidArgument,
				"Partition key provided either doesn't correspond to definition in the collection "+
					"or doesn't match partition key field values specified in the document."))

			return
		}

		etag, err := h.replaceDocument(r.Context(), coll, cfg, item, ifMatch(r))
		if err != nil {
			writeErr(w, err)
			return
		}

		h.addSystemProps(item, newDocLocation(coll, cfg))
		w.Header().Set("ETag", etag)
		writeJSON(w, http.StatusOK, item)
	case http.MethodPatch:
		h.patchDocumentRequest(w, r, coll, cfg, keyMap)
	case http.MethodDelete:
		if err := h.deleteDocument(r.Context(), coll, cfg, keyMap, ifMatch(r)); err != nil {
			writeErr(w, err)
			return
		}

		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

// isQuery returns true when the request is a Cosmos query (POST /docs with
// the documentdb-isquery flag).
func isQuery(r *http.Request) bool {
	if strings.EqualFold(r.Header.Get("X-Ms-Documentdb-Isquery"), "true") {
		return true
	}
	// The SDK marks continuation-page requests with the query media type
	// rather than repeating the isquery header.
	return strings.HasPrefix(r.Header.Get("Content-Type"), "application/query+json")
}

// docPartitionKey extracts the partition-key value from the
// x-ms-documentdb-partitionkey header. Real Cosmos requires this on every
// per-document request. The header value is a JSON array, e.g. `["pk-value"]`.
func docPartitionKey(r *http.Request) string {
	raw := r.Header.Get("X-Ms-Documentdb-Partitionkey")
	if raw == "" {
		return ""
	}

	var parsed []any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return ""
	}

	if len(parsed) == 0 {
		return ""
	}

	if s, ok := parsed[0].(string); ok {
		return s
	}

	return fmt.Sprintf("%v", parsed[0])
}

// scopeToPartition narrows a query's candidate documents to a single logical
// partition when the request pins one via x-ms-documentdb-partitionkey. A
// partition-scoped query in real Cosmos only ever sees its own partition's
// documents; without this filter a scoped `SELECT * FROM c` over a
// multi-partition container would leak every partition's rows, since the WHERE
// clause alone does not constrain the partition. The azcosmos SDK sends
// x-ms-documentdb-query-enablecrosspartition on every query by default, so the
// presence of the partition-key header, not that flag, is what scopes: a
// specific partition key always wins over the cross-partition permission, and
// only a query with no partition key header fans out across the container.
func scopeToPartition(r *http.Request, cfg *dbdriver.TableConfig, items []map[string]any) []map[string]any {
	if r.Header.Get("X-Ms-Documentdb-Partitionkey") == "" {
		return items
	}

	pkAttr := idAttr
	if cfg != nil && cfg.PartitionKey != "" {
		pkAttr = cfg.PartitionKey
	}

	pkVal := docPartitionKey(r)

	out := make([]map[string]any, 0, len(items))

	for _, it := range items {
		if fmt.Sprintf("%v", it[pkAttr]) == pkVal {
			out = append(out, it)
		}
	}

	return out
}

// buildKey constructs the key map the driver expects to look up a document by
// its (partition key, id) identity. pkAttr is the container's declared
// partition-key attribute name (e.g. "pk", "category"); pkVal is the value from
// the x-ms-documentdb-partitionkey header. When the partition key is /id (or
// unset) the id alone identifies the document.
func buildKey(pkAttr, pkVal, id string) map[string]any {
	key := map[string]any{idAttr: id}
	if pkAttr != "" && pkAttr != idAttr {
		key[pkAttr] = pkVal
	}

	return key
}

// partitionKeyMutated reports whether a replace body would move the document to
// a different partition than the one addressed by the request. Cosmos treats the
// partition key as immutable, so the body's partition-key value must match the
// x-ms-documentdb-partitionkey header. Only meaningful for a custom partition
// key: an /id (or unset) partition key is pinned by the request URL's document
// id. A body omitting the partition-key attribute is left to the normal write
// path (it stores under the same identity), so only a present-and-different
// value is flagged.
func partitionKeyMutated(cfg *dbdriver.TableConfig, headerPK string, item map[string]any) bool {
	if cfg == nil || cfg.PartitionKey == "" || cfg.PartitionKey == idAttr {
		return false
	}

	bodyPK, ok := item[cfg.PartitionKey]
	if !ok {
		return false
	}

	return fmt.Sprintf("%v", bodyPK) != headerPK
}

// partitionKeyMismatch reports whether a create names one logical partition
// in the x-ms-documentdb-partitionkey header while the body carries another
// value at the partition-key path. Real Cosmos rejects that with 400 rather
// than storing the document under either value. A request without the header,
// or a body without the attribute, is not a mismatch.
func partitionKeyMismatch(r *http.Request, cfg *dbdriver.TableConfig, item map[string]any) bool {
	if r.Header.Get("X-Ms-Documentdb-Partitionkey") == "" {
		return false
	}

	pkAttr := idAttr
	if cfg != nil && cfg.PartitionKey != "" {
		pkAttr = cfg.PartitionKey
	}

	bodyPK, ok := item[pkAttr]
	if !ok {
		return false
	}

	return fmt.Sprintf("%v", bodyPK) != docPartitionKey(r)
}

// isUpsert reports whether a document write carries the Cosmos upsert flag,
// which turns a create (POST /docs) into a create-or-replace and suppresses the
// duplicate-id conflict.
func isUpsert(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("X-Ms-Documentdb-Is-Upsert"), "true")
}

// ifMatch returns the If-Match precondition etag a replace/delete carries, or ""
// when none is set. The azcosmos SDK sends ItemOptions.IfMatchEtag as this
// header; the value is compared verbatim against the document's stored _etag.
func ifMatch(r *http.Request) string {
	return r.Header.Get("If-Match")
}

func partitionKeyAttribute(pk *partitionKeyDef) string {
	if pk == nil || len(pk.Paths) == 0 {
		return idAttr
	}

	// Cosmos paths look like "/myKey"; strip the leading slash.
	return strings.TrimPrefix(pk.Paths[0], "/")
}

func defaultPartitionKey() *partitionKeyDef {
	return &partitionKeyDef{Paths: []string{"/id"}, Kind: "Hash"}
}

func (h *Handler) makeDatabaseResource(account, id string) databaseResource {
	// The _rid doubles as the database's offer resource id (see createDatabase /
	// resourceRID). Qualifying by account keeps it unique across accounts so a
	// shared-throughput offer never collides between two accounts' same-named
	// databases; the displayed id stays the bare database name.
	key := dbNS(account, id)
	rid := resourceRID(key)

	return databaseResource{
		resource: resource{
			ID:    id,
			RID:   rid,
			Self:  "dbs/" + rid + "/",
			ETag:  `"` + rid + `"`,
			TS:    tsOf(h.meta.DatabaseUpdatedAt(key)),
			Attac: "attachments/",
		},
		Colls: "colls/",
		Users: "users/",
	}
}

func (h *Handler) makeContainerResource(
	account, db, id string, pk *partitionKeyDef, defaultTTL *int32, uk *uniqueKeyPolicy, indexing map[string]any,
) containerResource {
	// The container's _rid doubles as its offer resource id: the SDK reads _rid
	// off the container, then queries /offers by it. Qualifying by account and
	// database keeps the offer key unique across both (see recordOffer / qualify).
	table := qualify(account, db, id)
	rid := resourceRID(table)

	if pk == nil {
		pk = defaultPartitionKey()
	}

	return containerResource{
		resource: resource{
			ID:    id,
			RID:   rid,
			Self:  "dbs/" + resourceRID(dbNS(account, db)) + "/colls/" + rid + "/",
			ETag:  `"` + rid + `"`,
			TS:    tsOf(h.meta.ContainerUpdatedAt(table)),
			Attac: "attachments/",
		},
		Docs:            "docs/",
		Sprocs:          "sprocs/",
		Triggers:        "triggers/",
		UDFs:            "udfs/",
		Conflicts:       "conflicts/",
		PartitionKey:    pk,
		IndexingPolicy:  indexing,
		DefaultTTL:      defaultTTL,
		UniqueKeyPolicy: uk,
	}
}

// uniqueKeyPolicyFromDef re-wraps the attrsStore's flat []uniqueKeyDef back
// into the wire uniqueKeyPolicy shape for a Read/List response; nil when the
// container declared no unique keys, so the field is omitted rather than
// echoed as an empty policy.
func uniqueKeyPolicyFromDef(keys []uniqueKeyDef) *uniqueKeyPolicy {
	if len(keys) == 0 {
		return nil
	}

	return &uniqueKeyPolicy{UniqueKeys: keys}
}

// addSystemProps sets a document's system properties for a response: the
// rid-based _rid and _self are always derived from where the document lives
// (a client-sent value is ignored, as in real Cosmos); _etag and _ts come from
// the last write. A document written through the Go library has no _ts, so it
// answers with its container's.
func (h *Handler) addSystemProps(item map[string]any, loc docLocation) {
	if item == nil {
		return
	}

	id, _ := item[idAttr].(string)
	rid := loc.documentRID(item)
	item[sysRID] = rid
	item["_self"] = loc.selfLink(rid)

	if _, ok := item["_etag"]; !ok {
		item["_etag"] = `"` + id + `"`
	}

	if _, ok := item["_ts"]; !ok {
		item["_ts"] = tsOf(h.meta.ContainerUpdatedAt(loc.table))
	}

	if _, ok := item["_attachments"]; !ok {
		item["_attachments"] = "attachments/"
	}
}

// JSON helpers.

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "BadRequest", "invalid JSON: "+err.Error())
		return false
	}

	return true
}

// decodeDocument reads a document body, enforcing Cosmos's 2 MB item size
// limit (413 RequestEntityTooLarge) before decoding it.
func decodeDocument(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxDocumentBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "BadRequest", "read body: "+err.Error())
		return nil, false
	}

	if len(raw) > maxDocumentBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "RequestEntityTooLarge", "Request size is too large")
		return nil, false
	}

	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		writeError(w, http.StatusBadRequest, "BadRequest", "invalid JSON: "+err.Error())
		return nil, false
	}

	return out, true
}

func decodeAnyJSON(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	out := map[string]any{}
	if err := json.NewDecoder(r.Body).Decode(&out); err != nil {
		writeError(w, http.StatusBadRequest, "BadRequest", "invalid JSON: "+err.Error())
		return nil, false
	}

	return out, true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, errorEnvelope{Code: code, Message: msg})
}

func writeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errDocumentTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "RequestEntityTooLarge", "Request size is too large")
	case cerrors.IsNotFound(err):
		writeError(w, http.StatusNotFound, "NotFound", cerrors.Message(err))
	case cerrors.IsAlreadyExists(err):
		writeError(w, http.StatusConflict, "Conflict", cerrors.Message(err))
	case cerrors.IsInvalidArgument(err):
		writeError(w, http.StatusBadRequest, "BadRequest", cerrors.Message(err))
	case cerrors.IsFailedPrecondition(err):
		writeError(w, http.StatusPreconditionFailed, "PreconditionFailed", cerrors.Message(err))
	default:
		writeError(w, http.StatusInternalServerError, "InternalServerError", cerrors.Message(err))
	}
}
