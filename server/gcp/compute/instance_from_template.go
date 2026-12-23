package compute

import (
	"encoding/json"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// paramSourceTemplate is the instances.insert query parameter naming the
// instance template to start from.
const (
	paramSourceTemplate = "sourceInstanceTemplate"
	jsonNull            = "null"
)

// decodeInsert reads an instances.insert body. With sourceInstanceTemplate the
// template's properties are the starting point and every field the body sets
// replaces the template's field as a whole.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) decodeInsert(
	w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, req *instanceRequest,
) bool {
	ref := r.URL.Query().Get(paramSourceTemplate)
	if ref == "" {
		return gcprest.DecodeJSON(w, r, req)
	}

	var body map[string]json.RawMessage
	if !gcprest.DecodeJSON(w, r, &body) {
		return false
	}

	merged, ok := h.templateProperties(w, rp.Project, ref)
	if !ok {
		return false
	}

	for field, value := range body {
		if string(value) != jsonNull {
			merged[field] = value
		}
	}

	raw, err := json.Marshal(merged)
	if err == nil {
		err = json.Unmarshal(raw, req)
	}

	if err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return false
	}

	return true
}

// templateProperties returns the properties of the global or regional template
// ref names, writing the error when there is none.
func (h *Handler) templateProperties(w http.ResponseWriter, project, ref string) (map[string]json.RawMessage, bool) {
	backend, ok := h.compute.(templateBackend)
	if !ok {
		writeNotImplemented(w, paramSourceTemplate)
		return nil, false
	}

	tr := parseTemplateRef(project, ref)

	t, found := findTemplate(backend, tr.project, tr.region, tr.name)
	if !found {
		writeResourceNotFound(w, templatePath(tr.project, tr.region, tr.name))
		return nil, false
	}

	var spec struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}

	if err := json.Unmarshal(t.Spec, &spec); err != nil || spec.Properties == nil {
		spec.Properties = map[string]json.RawMessage{}
	}

	return spec.Properties, true
}
