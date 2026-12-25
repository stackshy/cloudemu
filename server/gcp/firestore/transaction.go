package firestore

import (
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
)

// transactionIDBytes is the length of the random token beginTransaction mints.
const transactionIDBytes = 16

// beginTransactionResponse mirrors google.firestore.v1.BeginTransactionResponse:
// the transaction id is a base64-encoded bytes token.
type beginTransactionResponse struct {
	Transaction string `json:"transaction"`
}

// beginTransaction handles POST .../documents:beginTransaction. The returned
// token is an opaque handle the client threads through its reads (batchGet /
// runQuery) and the final :commit. commit uses the registry populated by those
// reads to enforce optimistic concurrency: see transactionRegistry.
func (h *Handler) beginTransaction(w http.ResponseWriter, base string) {
	id := newTransactionID()
	h.txns.begin(id, requestScope(base).namespacePrefix())
	writeJSON(w, http.StatusOK, beginTransactionResponse{Transaction: id})
}

// transactionOptions mirrors google.firestore.v1.TransactionOptions. As on
// :beginTransaction, its readOnly/readWrite mode is accepted but not modeled.
type transactionOptions struct{}

// readSelector is the transaction part of the consistency selector that
// batchGet, runQuery and runAggregationQuery share: the id of an open
// transaction, or newTransaction options asking the read to start one. The
// Node client starts every read-write transaction this way instead of calling
// :beginTransaction.
type readSelector struct {
	Transaction    string              `json:"transaction,omitempty"`
	NewTransaction *transactionOptions `json:"newTransaction,omitempty"`
}

// readTransaction resolves sel to the transaction a read belongs to: "" for a
// plain read, sel.Transaction once it is checked as open in scope, or a newly
// begun id for newTransaction. started reports the last case, where the read
// must return the id in its first response entry.
func (h *Handler) readTransaction(sel readSelector, scope string) (id string, started bool, aerr *apiError) {
	switch {
	case sel.Transaction != "" && sel.NewTransaction != nil:
		return "", false, invalidArgument("Only one of transaction and newTransaction may be set.")
	case sel.NewTransaction != nil:
		id = newTransactionID()
		h.txns.begin(id, scope)

		return id, true, nil
	case sel.Transaction != "" && !h.txns.open(sel.Transaction, scope):
		return "", false, errUnknownTransaction()
	default:
		return sel.Transaction, false, nil
	}
}

// recordQueryReads adds the documents a query returned within transaction id
// to its read-set, so :commit aborts if one of them changes first. items are
// tagged with fieldCollPath (see tagItems). A document that only starts
// matching the query later is not tracked.
func (h *Handler) recordQueryReads(id string, base firestorePath, items []map[string]any) {
	if id == "" {
		return
	}

	for _, item := range items {
		coll, _ := item[fieldCollPath].(string)
		docID, _ := item[fieldID].(string)
		p := firestorePath{project: base.project, database: base.database, collection: coll, documentID: docID}
		h.txns.recordRead(id, p.documentName(), true, existingUpdateTime(item))
	}
}

// rollbackRequest mirrors the subset of google.firestore.v1.RollbackRequest we
// need: the transaction id whose read-set should be discarded.
type rollbackRequest struct {
	Transaction string `json:"transaction,omitempty"`
}

// rollback handles POST .../documents:rollback. There is no pending write
// state to discard (writes are only staged, never applied, until :commit), but
// the transaction's tracked read-set is discarded so it cannot leak.
func (h *Handler) rollback(w http.ResponseWriter, r *http.Request) {
	var req rollbackRequest

	if r.ContentLength != 0 {
		_ = decodeJSON(w, r, &req) // best-effort: an empty/malformed body is harmless
	}

	h.txns.end(req.Transaction)
	writeJSON(w, http.StatusOK, map[string]any{})
}

// txnTTL bounds how long an abandoned transaction's read-set is kept before
// being swept, so a client that begins a transaction but never commits or
// rolls back (crash, timeout, a RunTransaction retry that abandons a prior
// attempt's token) cannot leak memory indefinitely.
const txnTTL = 5 * time.Minute

// txnRead is a document's state as observed by a read within a transaction:
// whether it existed and, if so, its stored commit time. commit re-checks this
// against the document's current state (optimistic concurrency), matching real
// Firestore: a transaction that raced a conflicting write is aborted rather
// than silently applying a write computed from a stale read.
type txnRead struct {
	existed    bool
	updateTime time.Time
}

// txnState is one in-flight transaction's read-set plus a creation stamp for
// TTL sweeping.
type txnState struct {
	scope   string             // the project and database it was begun on
	reads   map[string]txnRead // keyed by full document resource name
	started time.Time
}

// transactionRegistry tracks the documents read within each open transaction
// so commit can detect a conflicting write that landed after the read and
// abort. Without this, concurrent read-modify-write transactions (e.g. two
// clients both incrementing a counter) silently lose updates instead of one
// being retried, since the in-memory store otherwise applies every commit's
// writes unconditionally.
type transactionRegistry struct {
	clock config.Clock
	mu    sync.Mutex
	state map[string]*txnState
}

func newTransactionRegistry(clock config.Clock) *transactionRegistry {
	return &transactionRegistry{clock: clock, state: make(map[string]*txnState)}
}

// open reports whether id was issued by begin for scope and is still unresolved.
func (tr *transactionRegistry) open(id, scope string) bool {
	tr.mu.Lock()
	defer tr.mu.Unlock()

	s, ok := tr.state[id]

	return ok && s.scope == scope && tr.clock.Now().Sub(s.started) <= txnTTL
}

// errUnknownTransaction is returned for a token that was never issued, has
// already been committed or rolled back, or has expired.
func errUnknownTransaction() *apiError {
	return invalidArgument("The referenced transaction has expired or is no longer valid.")
}

// begin opens a fresh, empty read-set for id, sweeping any entries that have
// outlived txnTTL.
func (tr *transactionRegistry) begin(id, scope string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()

	now := tr.clock.Now()

	for k, s := range tr.state {
		if now.Sub(s.started) > txnTTL {
			delete(tr.state, k)
		}
	}

	tr.state[id] = &txnState{scope: scope, reads: make(map[string]txnRead), started: now}
}

// recordRead notes that docName was observed (existed, updateTime) within
// transaction id. A blank or unknown id is a no-op; callers reject unknown ids
// before reading.
func (tr *transactionRegistry) recordRead(id, docName string, existed bool, updateTime time.Time) {
	tr.mu.Lock()
	defer tr.mu.Unlock()

	if s, ok := tr.state[id]; ok {
		s.reads[docName] = txnRead{existed: existed, updateTime: updateTime}
	}
}

// reads returns a snapshot copy of id's recorded read-set (nil if id is blank
// or unknown to the registry).
func (tr *transactionRegistry) reads(id string) map[string]txnRead {
	if id == "" {
		return nil
	}

	tr.mu.Lock()
	defer tr.mu.Unlock()

	s, ok := tr.state[id]
	if !ok {
		return nil
	}

	out := make(map[string]txnRead, len(s.reads))
	for k, v := range s.reads {
		out[k] = v
	}

	return out
}

// end discards id's read-set. Called once a transaction resolves, commit
// (successful or aborted) or rollback, so the registry never grows past the
// set of currently in-flight transactions (plus stragglers up to txnTTL).
func (tr *transactionRegistry) end(id string) {
	if id == "" {
		return
	}

	tr.mu.Lock()
	defer tr.mu.Unlock()

	delete(tr.state, id)
}

// newTransactionID returns a fresh base64-encoded token. A timestamp-seeded
// fallback keeps it non-empty even if the entropy source is unavailable.
func newTransactionID() string {
	buf := make([]byte, transactionIDBytes)
	if _, err := rand.Read(buf); err != nil {
		return base64.StdEncoding.EncodeToString([]byte(time.Now().UTC().Format(time.RFC3339Nano)))
	}

	return base64.StdEncoding.EncodeToString(buf)
}

// listCollectionIDsRequest mirrors the paging fields of ListCollectionIdsRequest.
type listCollectionIDsRequest struct {
	PageSize  int    `json:"pageSize"`
	PageToken string `json:"pageToken"`
}

// listCollectionIDsResponse mirrors ListCollectionIdsResponse.
type listCollectionIDsResponse struct {
	CollectionIDs []string `json:"collectionIds"`
	NextPageToken string   `json:"nextPageToken,omitempty"`
}

// listCollectionIDs handles POST .../documents:listCollectionIds (root) and the
// per-document variant .../documents/{coll}/{doc}:listCollectionIds. Collections
// are created lazily on first write and modeled as driver tables keyed by their
// full parent path, so the ids returned must be scoped to the request's parent:
// the root call returns only immediate top-level collections and a per-document
// call returns only that document's direct subcollections, each a single id
// segment, never a full nested path. base is the resource path before the
// ":listCollectionIds" action. The body (pageSize/pageToken) is optional; an
// absent body lists all matching ids.
func (h *Handler) listCollectionIDs(w http.ResponseWriter, r *http.Request, base string) {
	var req listCollectionIDsRequest

	if r.ContentLength != 0 && !decodeJSON(w, r, &req) {
		return
	}

	parent, perr := parseFirestorePath(base)
	if perr != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", perr.Error())
		return
	}

	names, err := h.db.ListTables(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	ids := immediateCollectionIDs(names, parent.namespacePrefix(), parent.parentPath())
	sort.Strings(ids)

	page, pgerr := pagination.Paginate(ids, req.PageToken, req.PageSize)
	if pgerr != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid pageToken")
		return
	}

	writeJSON(w, http.StatusOK, listCollectionIDsResponse{
		CollectionIDs: page.Items,
		NextPageToken: page.NextPageToken,
	})
}

// immediateCollectionIDs filters the driver table names (each a namespaced key
// "{project}\x00{database}\x00{parentPath}" where parentPath is a full path like
// "cities" or "cities/SF/landmarks") to the collection ids that are immediate
// children of parent within the given project/database namespace, returning only
// each match's final path segment. Tables outside nsPrefix (a different project
// or database) are skipped, so a query never leaks another tenant's collections.
// A parent of "" selects the namespace's top-level collections.
func immediateCollectionIDs(tables []string, nsPrefix, parent string) []string {
	seen := make(map[string]struct{}, len(tables))

	ids := make([]string, 0, len(tables))

	for _, t := range tables {
		if !strings.HasPrefix(t, nsPrefix) {
			continue
		}

		rest := t[len(nsPrefix):]

		if parent != "" {
			prefix := parent + "/"
			if !strings.HasPrefix(rest, prefix) {
				continue
			}

			rest = rest[len(prefix):]
		}

		// An immediate child collection is a single segment under the parent;
		// skip a deeper subcollection path (it has another "/") or an empty rest.
		if rest == "" || strings.Contains(rest, "/") {
			continue
		}

		if _, ok := seen[rest]; ok {
			continue
		}

		seen[rest] = struct{}{}

		ids = append(ids, rest)
	}

	return ids
}
