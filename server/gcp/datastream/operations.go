package datastream

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dsdriver "github.com/stackshy/cloudemu/v2/services/datastream/driver"
)

const (
	defaultPageSize = 500
	maxPageSize     = 500
)

// createResource handles POST .../{collection}?{idParam}=. The id is the query
// param, falling back to the trailing segment of the body name. A stream body
// with no state is seeded with the default (NOT_STARTED). The operation
// completes inline.
func (h *Handler) createResource(w http.ResponseWriter, r *http.Request, rt route, col *collection) {
	fields, bodyName, ok := decodeBody(w, r)
	if !ok {
		return
	}

	id := r.URL.Query().Get(col.idParam)
	if id == "" {
		id = lastSegment(bodyName)
	}

	col.seedState(fields)

	res, op, err := col.create(r.Context(), &dsdriver.Config{
		Project: rt.project, Location: rt.location, ID: id, Fields: fields,
	})
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writeResourceOperation(w, col, op, res)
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

	page, err := pagination.KeyedPage(all,
		func(v dsdriver.Resource) []string { return []string{v.ID, v.Location} }, pagination.Ascending,
		r.URL.Query().Get("pageToken"), pageSize(r))
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid pageToken"))
		return
	}

	items := make([]json.RawMessage, 0, len(page.Items))

	for i := range page.Items {
		raw, mErr := col.toResourceJSON(&page.Items[i])
		if mErr != nil {
			gcprest.WriteCErr(w, cerrors.New(cerrors.Internal, mErr.Error()))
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

	res, op, err := col.patch(r.Context(), &dsdriver.Config{
		Project: rt.project, Location: rt.location, ID: rt.name, Fields: fields,
	}, mask)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writeResourceOperation(w, col, op, res)
}

// deleteResource handles DELETE .../{collection}/{id}. The operation completes
// inline with a google.protobuf.Empty response.
func (h *Handler) deleteResource(w http.ResponseWriter, r *http.Request, rt route, col *collection) {
	op, err := col.del(r.Context(), rt.project, rt.location, rt.name)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, operationJSON{
		Name: op.Name, Done: true,
		Metadata: gcprest.OperationMetadata(opMetaTypeURL, op.CreateTime, op.TargetName, op.Type),
		Response: gcprest.EmptyAny(),
	})
}

// seedState seeds a stream create body with the default state when the caller
// supplies none, so a GET reports a stable state immediately (a connection
// profile has no state and no default). A caller-supplied state is left as-is.
func (c *collection) seedState(fields map[string]json.RawMessage) {
	if c.defaultState == "" {
		return
	}

	if _, ok := fields["state"]; !ok {
		fields["state"] = json.RawMessage(c.defaultState)
	}
}

// writeResource renders a driver resource as datastream/v1 wire JSON.
func writeResource(w http.ResponseWriter, col *collection, res *dsdriver.Resource) {
	raw, err := col.toResourceJSON(res)
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Internal, err.Error()))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

// writeResourceOperation writes a completed operation carrying the resource as
// its Any-typed response (create/patch).
func writeResourceOperation(w http.ResponseWriter, col *collection, op *dsdriver.Operation, res *dsdriver.Resource) {
	raw, err := col.toResourceJSON(res)
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Internal, err.Error()))
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, operationJSON{
		Name: op.Name, Done: true,
		Metadata: gcprest.OperationMetadata(opMetaTypeURL, op.CreateTime, op.TargetName, op.Type),
		Response: col.responseAny(raw),
	})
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
