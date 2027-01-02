package vpcaccess

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	vpcdriver "github.com/stackshy/cloudemu/v2/services/vpcaccess/driver"
)

const (
	defaultPageSize = 500
	maxPageSize     = 500
)

// createConnector handles POST .../connectors?connectorId=. The id is the query
// param, falling back to the trailing segment of the body name. The operation
// completes inline.
func (h *Handler) createConnector(w http.ResponseWriter, r *http.Request, rt route) {
	fields, bodyName, ok := decodeBody(w, r)
	if !ok {
		return
	}

	id := r.URL.Query().Get(connectorIDParam)
	if id == "" {
		id = lastSegment(bodyName)
	}

	res, op, err := h.db.CreateConnector(r.Context(), &vpcdriver.Config{
		Project: rt.project, Location: rt.location, ID: id, Fields: fields,
	})
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writeResourceOperation(w, op, res)
}

// getConnector handles GET .../connectors/{id}.
func (h *Handler) getConnector(w http.ResponseWriter, r *http.Request, rt route) {
	res, err := h.db.GetConnector(r.Context(), rt.project, rt.location, rt.name)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writeConnector(w, res)
}

// listConnectors handles GET .../connectors, scoped to the request's project+
// location and ordered by resource name.
func (h *Handler) listConnectors(w http.ResponseWriter, r *http.Request, rt route) {
	all, err := h.db.ListConnectors(r.Context(), rt.project, rt.location)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	page, err := pagination.KeyedPage(all,
		func(v vpcdriver.Resource) []string { return []string{v.ID, v.Location} }, pagination.Ascending,
		r.URL.Query().Get("pageToken"), pageSize(r))
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid pageToken"))
		return
	}

	items := make([]json.RawMessage, 0, len(page.Items))

	for i := range page.Items {
		raw, mErr := toResourceJSON(&page.Items[i])
		if mErr != nil {
			gcprest.WriteCErr(w, cerrors.New(cerrors.Internal, mErr.Error()))
			return
		}

		items = append(items, raw)
	}

	gcprest.WriteJSON(w, http.StatusOK, map[string]any{
		"connectors":    items,
		"nextPageToken": page.NextPageToken,
	})
}

// patchConnector handles PATCH .../connectors/{id}?updateMask=. The driver
// applies the mask. The operation completes inline.
func (h *Handler) patchConnector(w http.ResponseWriter, r *http.Request, rt route) {
	fields, _, ok := decodeBody(w, r)
	if !ok {
		return
	}

	mask := parseMask(r.URL.Query().Get("updateMask"))

	res, op, err := h.db.PatchConnector(r.Context(), &vpcdriver.Config{
		Project: rt.project, Location: rt.location, ID: rt.name, Fields: fields,
	}, mask)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writeResourceOperation(w, op, res)
}

// deleteConnector handles DELETE .../connectors/{id}. The operation completes
// inline with a google.protobuf.Empty response.
func (h *Handler) deleteConnector(w http.ResponseWriter, r *http.Request, rt route) {
	op, err := h.db.DeleteConnector(r.Context(), rt.project, rt.location, rt.name)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, operationJSON{
		Name: op.Name, Done: true,
		Metadata: operationMetadata(op.CreateTime, op.TargetName, op.Type),
		Response: gcprest.EmptyAny(),
	})
}

// parseMask splits a comma-separated updateMask query param into field paths,
// each segment under its JSON name.
func parseMask(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}

	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))

	for _, p := range parts {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}

		segments := strings.Split(p, ".")
		for i := range segments {
			segments[i] = jsonName(segments[i])
		}

		out = append(out, strings.Join(segments, "."))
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
