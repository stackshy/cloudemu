package firestore

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// transactionOptions mirrors google.firestore.v1.TransactionOptions. When it
// selects no mode, :beginTransaction opens a read-write transaction and the
// newTransaction of a read opens a read-only one.
type transactionOptions struct {
	ReadOnly *struct {
		ReadTime *string `json:"readTime"`
	} `json:"readOnly"`
	ReadWrite *struct{} `json:"readWrite"`
}

func (o *transactionOptions) readOnly() bool { return o != nil && o.ReadOnly != nil }

// supported refuses a read-only transaction at a past time: only the current
// documents are kept. It writes the error response and returns false then.
func (o *transactionOptions) supported(w http.ResponseWriter) bool {
	if !o.readOnly() || o.ReadOnly.ReadTime == nil {
		return true
	}

	writeError(w, http.StatusNotImplemented, statusUnimplemented, "readOnly.readTime is not supported")

	return false
}

// readSelector is the transaction part of the consistency selector of
// batchGet, runQuery and runAggregationQuery. The Node client starts its
// transactions with newTransaction instead of calling :beginTransaction.
type readSelector struct {
	Transaction    string              `json:"transaction,omitempty"`
	NewTransaction *transactionOptions `json:"newTransaction,omitempty"`
}

// newTransaction is the transaction the read opens, or nil. It is read-only
// unless the request selects readWrite.
func (s readSelector) newTransaction() *dbdriver.FirestoreTransactionOptions {
	if s.NewTransaction == nil {
		return nil
	}

	return &dbdriver.FirestoreTransactionOptions{
		ReadOnly: s.NewTransaction.readOnly() || s.NewTransaction.ReadWrite == nil,
	}
}

// query decodes a structured query that runs inside the selected transaction.
func (s readSelector) query(parent firestorePath, q *structuredQuery) dbdriver.FirestoreQuery {
	out := driverQuery(parent, q)
	out.Transaction, out.NewTransaction = s.Transaction, s.newTransaction()

	return out
}

// beginTransactionRequest mirrors google.firestore.v1.BeginTransactionRequest.
type beginTransactionRequest struct {
	Options *transactionOptions `json:"options"`
}

// beginTransactionResponse mirrors google.firestore.v1.BeginTransactionResponse:
// the transaction id is a base64-encoded bytes token.
type beginTransactionResponse struct {
	Transaction string `json:"transaction"`
}

// beginTransaction handles POST .../documents:beginTransaction. The client
// sends the returned token with its reads and the final :commit.
func (h *Handler) beginTransaction(w http.ResponseWriter, r *http.Request, base string) {
	var req beginTransactionRequest

	if r.ContentLength != 0 && !decodeJSON(w, r, &req) {
		return
	}

	if !req.Options.supported(w) {
		return
	}

	scope := requestScope(base)

	begin := h.docs.BeginTransaction
	if req.Options.readOnly() {
		begin = h.docs.BeginReadOnlyTransaction
	}

	id, err := begin(r.Context(), scope.project, scope.database)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, beginTransactionResponse{Transaction: id})
}

// rollbackRequest mirrors the subset of google.firestore.v1.RollbackRequest we
// need: the transaction to drop.
type rollbackRequest struct {
	Transaction string `json:"transaction,omitempty"`
}

// rollback handles POST .../documents:rollback.
func (h *Handler) rollback(w http.ResponseWriter, r *http.Request) {
	var req rollbackRequest

	if r.ContentLength != 0 {
		_ = decodeJSON(w, r, &req) // best-effort: an empty/malformed body is harmless
	}

	if err := h.docs.RollbackTransaction(r.Context(), req.Transaction); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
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

	page, pgerr := pagination.KeyedPage(ids, func(id string) []string { return []string{id} }, pagination.Ascending,
		req.PageToken, req.PageSize)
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
