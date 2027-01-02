package cosmosdb

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

func (h *Handler) documentCollection(w http.ResponseWriter, r *http.Request, account, db, coll string) {
	table := qualify(account, db, coll)

	switch r.Method {
	case http.MethodPost:
		// Cosmos overloads POST /docs for both create and query depending on
		// the x-ms-documentdb-isquery header.
		if IsQuery(r) {
			h.queryDocuments(w, r, table)
			return
		}

		h.createDocument(w, r, table)
	case http.MethodGet:
		h.listDocuments(w, r, table)
	default:
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func (h *Handler) createDocument(w http.ResponseWriter, r *http.Request, coll string) {
	item, ok := h.decodeDocument(w, r)
	if !ok {
		return
	}

	if err := h.db.CheckNewDocument(coll, item, partitionKeyHeader(r)); err != nil {
		writeErr(w, err)
		return
	}

	cfg, err := h.db.DescribeTable(r.Context(), coll)
	if err != nil {
		writeErr(w, err)
		return
	}

	mode := dbdriver.CosmosCreate
	if isUpsert(r) {
		mode = dbdriver.CosmosUpsert
	}

	stored, created, err := h.db.WriteDocument(r.Context(), coll, item, mode, ifMatch(r))
	if err != nil {
		writeErr(w, err)
		return
	}

	// An upsert that replaced an existing document answers 200; a create (or an
	// upsert that created) answers 201.
	status := http.StatusCreated
	if !created {
		status = http.StatusOK
	}

	writeDocument(w, status, stored, newDocLocation(coll, cfg))
}

// readDocument serves the GET case of documentResource.
func (h *Handler) readDocument(w http.ResponseWriter, r *http.Request, coll string, cfg *dbdriver.TableConfig, keyMap map[string]any) {
	item, err := h.db.GetItem(r.Context(), coll, keyMap)
	if err != nil {
		writeErr(w, err)
		return
	}

	if etag, ok := item["_etag"].(string); ok && etag != "" && r.Header.Get("If-None-Match") == etag {
		w.Header().Set("ETag", etag)
		w.WriteHeader(http.StatusNotModified)

		return
	}

	writeDocument(w, http.StatusOK, item, newDocLocation(coll, cfg))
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

	items := result.Items
	cfg, _ := h.db.DescribeTable(r.Context(), coll)
	loc := newDocLocation(coll, cfg)

	docs := make([]any, 0, len(items))

	for i := range items {
		addSystemProps(items[i], loc)
		docs = append(docs, items[i])
	}

	if result.NextPageToken != "" {
		w.Header().Set("X-Ms-Continuation", result.NextPageToken)
	}

	writeJSON(w, http.StatusOK, documentsList{
		RID:       listRID,
		Documents: docs,
		Count:     len(docs),
	})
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
		h.replaceDocument(w, r, coll, cfg, pk, id)
	case http.MethodPatch:
		h.patchDocument(w, r, coll, cfg, keyMap)
	case http.MethodDelete:
		if _, err := h.db.DeleteDocument(r.Context(), coll, keyMap, ifMatch(r)); err != nil {
			writeErr(w, err)
			return
		}

		w.WriteHeader(http.StatusNoContent)
	default:
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

// replaceDocument serves the PUT case of documentResource.
func (h *Handler) replaceDocument(w http.ResponseWriter, r *http.Request, coll string, cfg *dbdriver.TableConfig, pk, id string) {
	item, ok := h.decodeDocument(w, r)
	if !ok {
		return
	}

	if _, exists := item[idAttr]; !exists {
		item[idAttr] = id
	}

	if err := h.db.CheckReplacement(coll, item, pk); err != nil {
		writeErr(w, err)
		return
	}

	stored, _, err := h.db.WriteDocument(r.Context(), coll, item, dbdriver.CosmosReplace, ifMatch(r))
	if err != nil {
		writeErr(w, err)
		return
	}

	writeDocument(w, http.StatusOK, stored, newDocLocation(coll, cfg))
}

// patchDocument serves the PATCH case of documentResource.
func (h *Handler) patchDocument(w http.ResponseWriter, r *http.Request, coll string, cfg *dbdriver.TableConfig, keyMap map[string]any) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	var patch dbdriver.CosmosPatch
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "invalid JSON: "+err.Error()))
		return
	}

	stored, err := h.db.PatchDocument(r.Context(), coll, keyMap, &patch, ifMatch(r))
	if err != nil {
		writeErr(w, err)
		return
	}

	writeDocument(w, http.StatusOK, stored, newDocLocation(coll, cfg))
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

// partitionKeyHeader returns the partition key a request names, or nil.
func partitionKeyHeader(r *http.Request) *string {
	if r.Header.Get("X-Ms-Documentdb-Partitionkey") == "" {
		return nil
	}

	pk := docPartitionKey(r)

	return &pk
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

// addSystemProps sets the system properties a response adds to a document: the
// rid-based _rid and _self are always derived from where the document lives (a
// client-sent value is ignored, as in real Cosmos). _etag and _ts are stored
// with the document.
func addSystemProps(item map[string]any, loc docLocation) {
	rid := loc.documentRID(item)
	item[sysRID] = rid
	item["_self"] = loc.selfLink(rid)

	if _, ok := item["_attachments"]; !ok {
		item["_attachments"] = attachmentsLink
	}
}

// writeDocument answers with a stored document and its _etag.
func writeDocument(w http.ResponseWriter, status int, item map[string]any, loc docLocation) {
	if etag, ok := item["_etag"].(string); ok {
		w.Header().Set("ETag", etag)
	}

	addSystemProps(item, loc)
	writeJSON(w, status, item)
}

// decodeDocument reads a document body, enforcing Cosmos's 2 MB item size
// limit (413 RequestEntityTooLarge) before decoding it.
func (h *Handler) decodeDocument(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, dbdriver.CosmosMaxDocumentBytes+1))
	if err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "read body: "+err.Error()))
		return nil, false
	}

	if err := h.db.CheckDocumentSize(len(raw)); err != nil {
		writeErr(w, err)
		return nil, false
	}

	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "invalid JSON: "+err.Error()))
		return nil, false
	}

	return out, true
}
