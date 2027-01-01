package nosql

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// serveIndexes routes the index collection and a single index within it.
func (h *Handler) serveIndexes(w http.ResponseWriter, r *http.Request, rt route) {
	if rt.Name == "" {
		switch r.Method {
		case http.MethodPost:
			h.createIndex(w, r, rt.ID)
		case http.MethodGet:
			h.listIndexes(w, r, rt.ID)
		default:
			methodNotAllowed(w, r)
		}

		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getIndex(w, r, rt.ID, rt.Name)
	case http.MethodDelete:
		h.deleteIndex(w, r, rt.ID, rt.Name)
	default:
		methodNotAllowed(w, r)
	}
}

func (h *Handler) createIndex(w http.ResponseWriter, r *http.Request, tableID string) {
	var req createIndexRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	spec := dbdriver.OCIIndexSpec{Name: req.Name}

	for _, k := range req.Keys {
		spec.JSONKeys = spec.JSONKeys || k.JSONPath != "" || k.JSONFieldType != ""
		spec.Columns = append(spec.Columns, k.ColumnName)
	}

	compartmentID := compartmentOf(r, req.CompartmentID)

	if _, err := h.extras.CreateOCIIndex(r.Context(), compartmentID, tableID, spec, req.IsIfNotExists); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	accepted(w, r)
}

// listIndexes returns a table's indexes. Real OCI marks compartmentId
// optional here; CloudEmu requires it so every list is compartment-scoped.
func (h *Handler) listIndexes(w http.ResponseWriter, r *http.Request, tableID string) {
	compartmentID, given := ocirest.RequireCompartmentID(w, r)
	if !given {
		return
	}

	table, ok := h.findTable(w, r, compartmentID, tableID)
	if !ok {
		return
	}

	indexes, err := h.extras.ListOCIIndexes(r.Context(), compartmentID, tableID, r.URL.Query().Get("name"))
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	items := make([]indexBody, 0, len(indexes))
	for i := range indexes {
		items = append(items, toIndexBody(&indexes[i], table))
	}

	ocirest.WriteJSON(w, r, http.StatusOK, indexCollection{Items: paginate(w, r, items)})
}

func (h *Handler) getIndex(w http.ResponseWriter, r *http.Request, tableID, name string) {
	compartmentID := ocirest.CompartmentID(r)

	table, ok := h.findTable(w, r, compartmentID, tableID)
	if !ok {
		return
	}

	idx, err := h.extras.GetOCIIndex(r.Context(), compartmentID, tableID, name)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, toIndexBody(idx, table))
}

func (h *Handler) deleteIndex(w http.ResponseWriter, r *http.Request, tableID, name string) {
	compartmentID := ocirest.CompartmentID(r)

	ifExists := isIfExists(r)

	if err := h.extras.DeleteOCIIndex(r.Context(), compartmentID, tableID, name, ifExists); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	accepted(w, r)
}
