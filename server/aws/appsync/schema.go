package appsync

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/appsync/driver"
)

// serveSchemaCreation routes /v1/apis/{apiId}/schemacreation.
func (h *Handler) serveSchemaCreation(w http.ResponseWriter, r *http.Request, apiID string) {
	switch r.Method {
	case http.MethodPost:
		h.startSchemaCreation(w, r, apiID)
	case http.MethodGet:
		h.getSchemaCreationStatus(w, r, apiID)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) startSchemaCreation(w http.ResponseWriter, r *http.Request, apiID string) {
	raw, ok := decodeBodyMap(w, r)
	if !ok {
		return
	}

	var body struct {
		Definition []byte `json:"definition"`
	}

	if !unmarshalBody(w, raw, &body) {
		return
	}

	status, err := h.as.StartSchemaCreation(r.Context(), apiID, body.Definition)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{keyStatus: status})
}

func (h *Handler) getSchemaCreationStatus(w http.ResponseWriter, r *http.Request, apiID string) {
	st, err := h.as.GetSchemaCreationStatus(r.Context(), apiID)
	if err != nil {
		writeErr(w, err)

		return
	}

	out := map[string]any{keyStatus: st.Status}
	if st.Details != "" {
		out["details"] = st.Details
	}

	writeJSON(w, out)
}

// serveIntrospection serves GET /v1/apis/{apiId}/schema. The response body is
// the raw schema document, not a JSON envelope.
func (h *Handler) serveIntrospection(w http.ResponseWriter, r *http.Request, apiID string) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)

		return
	}

	schema, err := h.as.GetIntrospectionSchema(r.Context(), apiID, r.URL.Query().Get("format"))
	if err != nil {
		writeErr(w, err)

		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)

	_, _ = w.Write(schema) //nolint:gosec // raw schema document served as application/octet-stream, not HTML.
}

// serveTypes routes /v1/apis/{apiId}/types and everything below it.
func (h *Handler) serveTypes(w http.ResponseWriter, r *http.Request, apiID string, rest []string) {
	switch {
	case len(rest) == 0:
		h.serveTypeCollection(w, r, apiID)
	case len(rest) == 1:
		h.serveTypeItem(w, r, apiID, rest[0])
	case rest[1] == segResolvers:
		h.serveResolvers(w, r, apiID, rest[0], rest[2:])
	default:
		notFoundPath(w, r.URL.Path)
	}
}

func (h *Handler) serveTypeCollection(w http.ResponseWriter, r *http.Request, apiID string) {
	switch r.Method {
	case http.MethodPost:
		h.createType(w, r, apiID)
	case http.MethodGet:
		h.listTypes(w, r, apiID)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) serveTypeItem(w http.ResponseWriter, r *http.Request, apiID, name string) {
	switch r.Method {
	case http.MethodGet:
		h.getType(w, r, apiID, name)
	case http.MethodPost:
		h.updateType(w, r, apiID, name)
	case http.MethodDelete:
		if err := h.as.DeleteType(r.Context(), apiID, name); err != nil {
			writeErr(w, err)

			return
		}

		writeJSON(w, map[string]any{})
	default:
		methodNotAllowed(w)
	}
}

type typeBody struct {
	Definition string `json:"definition"`
	Format     string `json:"format"`
}

func (h *Handler) createType(w http.ResponseWriter, r *http.Request, apiID string) {
	raw, ok := decodeBodyMap(w, r)
	if !ok {
		return
	}

	var body typeBody
	if !unmarshalBody(w, raw, &body) {
		return
	}

	out, err := h.as.CreateType(r.Context(), &driver.TypeInput{APIID: apiID, Definition: body.Definition, Format: body.Format})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{keyType: typeToWire(out)})
}

func (h *Handler) updateType(w http.ResponseWriter, r *http.Request, apiID, name string) {
	raw, ok := decodeBodyMap(w, r)
	if !ok {
		return
	}

	var body typeBody
	if !unmarshalBody(w, raw, &body) {
		return
	}

	out, err := h.as.UpdateType(r.Context(), &driver.TypeInput{
		APIID: apiID, TypeName: name, Definition: body.Definition, Format: body.Format,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{keyType: typeToWire(out)})
}

func (h *Handler) getType(w http.ResponseWriter, r *http.Request, apiID, name string) {
	out, err := h.as.GetType(r.Context(), apiID, name, r.URL.Query().Get("format"))
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{keyType: typeToWire(out)})
}

func (h *Handler) listTypes(w http.ResponseWriter, r *http.Request, apiID string) {
	types, next, err := h.as.ListTypes(r.Context(), apiID, r.URL.Query().Get("format"), pageFromQuery(r))
	if err != nil {
		writeErr(w, err)

		return
	}

	out := make([]map[string]any, 0, len(types))
	for i := range types {
		out = append(out, typeToWire(&types[i]))
	}

	writeJSON(w, withNext(map[string]any{"types": out}, next))
}

func typeToWire(t *driver.Type) map[string]any {
	out := map[string]any{keyName: t.Name, "arn": t.ARN, "definition": t.Definition, "format": t.Format}
	if t.Description != "" {
		out["description"] = t.Description
	}

	return out
}
