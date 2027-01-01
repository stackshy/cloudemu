package nosql

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// createTable creates a table from its DDL statement. Real OCI runs it
// asynchronously, so the response is a 202 carrying the work request.
func (h *Handler) createTable(w http.ResponseWriter, r *http.Request) {
	var req createTableRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	spec := dbdriver.OCITableSpec{
		Name:              req.Name,
		CompartmentID:     req.CompartmentID,
		DDLStatement:      req.DDLStatement,
		Limits:            fromLimitsBody(req.TableLimits),
		IsAutoReclaimable: req.IsAutoReclaimable,
		FreeformTags:      req.FreeformTags,
	}

	if _, err := h.extras.CreateOCITable(r.Context(), spec); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	accepted(w, r)
}

// listTables returns the tables in a compartment. compartmentId is required,
// as it is in real OCI; the optional name and lifecycleState parameters narrow
// the listing, and sortBy and sortOrder order it, timeCreated DESC by default.
func (h *Handler) listTables(w http.ResponseWriter, r *http.Request) {
	compartmentID, given := ocirest.RequireCompartmentID(w, r)
	if !given {
		return
	}

	q := r.URL.Query()

	tables, err := h.extras.FindOCITables(r.Context(), dbdriver.OCITableFilter{
		CompartmentID:  compartmentID,
		Name:           q.Get("name"),
		LifecycleState: q.Get("lifecycleState"),
		SortBy:         q.Get("sortBy"),
		SortOrder:      q.Get("sortOrder"),
	})
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	items := make([]tableBody, 0, len(tables))
	for i := range tables {
		items = append(items, toTableBody(&tables[i]))
	}

	ocirest.WriteJSON(w, r, http.StatusOK, tableCollection{Items: paginate(w, r, items)})
}

func (h *Handler) getTable(w http.ResponseWriter, r *http.Request, id string) {
	table, ok := h.findTable(w, r, ocirest.CompartmentID(r), id)
	if !ok {
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, toTableBody(table))
}

// findTable reads a table and answers the request if there is none.
func (h *Handler) findTable(w http.ResponseWriter, r *http.Request, compartmentID, id string) (*dbdriver.OCITable, bool) {
	table, err := h.extras.GetOCITable(r.Context(), compartmentID, id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return nil, false
	}

	return table, true
}

// updateTable applies an ALTER TABLE statement, new limits and new tags.
func (h *Handler) updateTable(w http.ResponseWriter, r *http.Request, id string) {
	var req updateTableRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	upd := dbdriver.OCITableUpdate{
		DDLStatement:      req.DDLStatement,
		IsAutoReclaimable: req.IsAutoReclaimable,
		FreeformTags:      req.FreeformTags,
	}

	if req.TableLimits != nil {
		limits := fromLimitsBody(req.TableLimits)
		upd.Limits = &limits
	}

	compartmentID := compartmentOf(r, req.CompartmentID)

	if _, err := h.extras.UpdateOCITable(r.Context(), compartmentID, id, upd); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	accepted(w, r)
}

func (h *Handler) deleteTable(w http.ResponseWriter, r *http.Request, id string) {
	compartmentID := ocirest.CompartmentID(r)

	if _, err := h.extras.DeleteOCITable(r.Context(), compartmentID, id, isIfExists(r)); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	accepted(w, r)
}

func (h *Handler) changeCompartment(w http.ResponseWriter, r *http.Request, id string) {
	var req changeCompartmentRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	compartmentID := compartmentOf(r, req.FromCompartmentID)

	if _, err := h.extras.ChangeOCITableCompartment(r.Context(), compartmentID, id, req.ToCompartmentID); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	accepted(w, r)
}

// isIfExists reads the isIfExists flag OCI's delete routes take.
func isIfExists(r *http.Request) bool { return r.URL.Query().Get("isIfExists") == "true" }

// compartmentOf takes the compartment a request body names, falling back to
// the compartmentId query parameter. OCI puts it in the body on the routes
// that have one and in the query string on the rest.
func compartmentOf(r *http.Request, body string) string {
	if body != "" {
		return body
	}

	return ocirest.CompartmentID(r)
}
