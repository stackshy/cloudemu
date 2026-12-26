package gkebackup

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/gcp/opmeta"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	gkbdriver "github.com/stackshy/cloudemu/v2/services/gkebackup/driver"
)

const (
	defaultPageSize = 500
	maxPageSize     = 500
)

// createResource handles POST .../{collection}?{idParam}=. The id is the query
// param (accepting both the camelCase backupPlanId/restorePlanId and the
// snake_case backup_plan_id/restore_plan_id the Terraform google provider
// sends), falling back to the trailing segment of the body name. The operation
// completes inline.
func (h *Handler) createResource(w http.ResponseWriter, r *http.Request, rt route, col *collection) {
	fields, bodyName, ok := decodeBody(w, r)
	if !ok {
		return
	}

	id := col.createID(r, bodyName)
	if id == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "invalidArgument", col.idParam+" is required")
		return
	}

	res, op, err := col.create(r.Context(), &gkbdriver.Config{
		Project: rt.project, Location: rt.location, ID: id, Fields: fields,
	})
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.writeResourceOperation(w, col, op, res)
}

// createID resolves the resource id for a create: the camelCase id query param,
// then the snake_case variant the Terraform provider sends, then the trailing
// segment of the body name.
func (c *collection) createID(r *http.Request, bodyName string) string {
	if id := r.URL.Query().Get(c.idParam); id != "" {
		return id
	}

	if id := r.URL.Query().Get(snakeCase(c.idParam)); id != "" {
		return id
	}

	return lastSegment(bodyName)
}

// getResource handles GET .../{collection}/{id}.
func (*Handler) getResource(w http.ResponseWriter, r *http.Request, rt route, col *collection) {
	res, err := col.get(r.Context(), rt.project, rt.location, rt.name)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writeResource(w, col, res)
}

// listResources handles GET .../{collection}, scoped to the request's project+
// location and ordered by resource name.
func (*Handler) listResources(w http.ResponseWriter, r *http.Request, rt route, col *collection) {
	all, err := col.list(r.Context(), rt.project, rt.location)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	page, err := pagination.PaginateSorted(all,
		func(a, b gkbdriver.Resource) bool { return a.ID < b.ID },
		r.URL.Query().Get("pageToken"), pageSize(r))
	if err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "invalid pageToken")
		return
	}

	items := make([]json.RawMessage, 0, len(page.Items))

	for i := range page.Items {
		raw, mErr := col.toResourceJSON(&page.Items[i])
		if mErr != nil {
			gcprest.WriteError(w, http.StatusInternalServerError, "internalError", mErr.Error())
			return
		}

		items = append(items, raw)
	}

	gcprest.WriteJSON(w, http.StatusOK, map[string]any{
		col.seg:         items,
		"nextPageToken": page.NextPageToken,
	})
}

// patchResource handles PATCH .../{collection}/{id}?updateMask=. Only the masked
// top-level fields mutate. The operation completes inline.
func (h *Handler) patchResource(w http.ResponseWriter, r *http.Request, rt route, col *collection) {
	fields, _, ok := decodeBody(w, r)
	if !ok {
		return
	}

	mask := parseMask(r.URL.Query().Get("updateMask"))

	res, op, err := col.patch(r.Context(), &gkbdriver.Config{
		Project: rt.project, Location: rt.location, ID: rt.name, Fields: fields,
	}, mask)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.writeResourceOperation(w, col, op, res)
}

// deleteResource handles DELETE .../{collection}/{id}. The operation completes
// inline with an empty response.
func (h *Handler) deleteResource(w http.ResponseWriter, r *http.Request, rt route, col *collection) {
	op, err := col.del(r.Context(), rt.project, rt.location, rt.name)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, h.doneOperation(op, opmeta.Empty()))
}

// serveOperation resolves a (done) long-running operation poll for a standalone
// package server (no shared registry). The operation resource name is the
// request path without the /v1/ version prefix.
func (h *Handler) serveOperation(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	name := strings.TrimPrefix(r.URL.Path, "/v1/")

	op, err := h.db.GetOperation(r.Context(), name)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, operationJSON{
		Name: op.Name, Done: true, Metadata: operationMetadata(op), Response: opmeta.PolledResponse(op.Type),
	})
}

// writeResource renders a driver resource as gkebackup/v1 wire JSON.
func writeResource(w http.ResponseWriter, col *collection, res *gkbdriver.Resource) {
	raw, err := col.toResourceJSON(res)
	if err != nil {
		gcprest.WriteError(w, http.StatusInternalServerError, "internalError", err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

// writeResourceOperation writes a completed operation carrying the resource as
// its Any-typed response (create/patch).
func (h *Handler) writeResourceOperation(
	w http.ResponseWriter, col *collection, op *gkbdriver.Operation, res *gkbdriver.Resource,
) {
	raw, err := col.toResourceJSON(res)
	if err != nil {
		gcprest.WriteError(w, http.StatusInternalServerError, "internalError", err.Error())
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, h.doneOperation(op, col.responseAny(raw)))
}

// doneOperation builds a completed google.longrunning.Operation and records it
// with the shared LRO poller (a no-op on a nil registry) so a client polling the
// returned name resolves the same done operation (with its response
// and metadata).
func (h *Handler) doneOperation(op *gkbdriver.Operation, resp json.RawMessage) operationJSON {
	meta := operationMetadata(op)

	if h.ops != nil {
		h.ops.RegisterWithMetadata(op.Name, resp, meta)
	}

	return operationJSON{Name: op.Name, Done: true, Metadata: meta, Response: resp}
}

// opMetaTypeURL is the Any type URL of the service's OperationMetadata.
const opMetaTypeURL = "type.googleapis.com/google.cloud.gkebackup.v1.OperationMetadata"

// operationMetadata returns op's OperationMetadata as an Any, or nil for an
// operation this server did not create.
func operationMetadata(op *gkbdriver.Operation) json.RawMessage {
	return opmeta.Metadata(opMetaTypeURL, op.CreateTime, op.TargetName, op.Type)
}

// parseMask splits a comma-separated updateMask query param into field paths.
func parseMask(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}

	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))

	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}

	return out
}

// snakeCase rewrites a lowerCamelCase identifier to snake_case, so the camelCase
// idParam yields the snake_case query key the Terraform google provider sends
// (backupPlanId -> backup_plan_id).
func snakeCase(s string) string {
	var b strings.Builder

	for _, r := range s {
		if r >= 'A' && r <= 'Z' {
			b.WriteByte('_')
			b.WriteRune(r + ('a' - 'A'))
		} else {
			b.WriteRune(r)
		}
	}

	return b.String()
}

// lastSegment returns the trailing path segment of a resource name.
func lastSegment(name string) string {
	if i := strings.LastIndex(name, "/"); i >= 0 {
		return name[i+1:]
	}

	return name
}

// pageSize reads ?pageSize, clamping to a sane default and ceiling.
func pageSize(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("pageSize"))
	if err != nil || n <= 0 {
		return defaultPageSize
	}

	if n > maxPageSize {
		return maxPageSize
	}

	return n
}
