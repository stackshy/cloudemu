package compute

import (
	"bytes"
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// paramSourceTemplate is the instances.insert query parameter naming the
// instance template to start from.
const paramSourceTemplate = "sourceInstanceTemplate"

// decodeInsert reads an instances.insert body. With sourceInstanceTemplate the
// body is applied to the template's properties as a JSON merge patch
// (RFC 7396): objects merge member by member, any other value replaces the
// template's, and null removes it. labels is the exception: instances.insert
// treats it as a repeated field, so the body's labels replace the template's.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) decodeInsert(
	w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, req *instanceRequest,
) bool {
	ref := r.URL.Query().Get(paramSourceTemplate)
	if ref == "" {
		return gcprest.DecodeJSON(w, r, req)
	}

	var body map[string]any
	if !gcprest.DecodeJSON(w, r, &body) {
		return false
	}

	properties, ok := h.templateProperties(w, r, rp.Project, ref)
	if !ok {
		return false
	}

	if _, set := body["labels"]; set {
		delete(properties, "labels")
	}

	raw, err := json.Marshal(mergePatchValue(properties, body))
	if err == nil {
		err = json.Unmarshal(raw, req)
	}

	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, err.Error()))
		return false
	}

	return true
}

// mergePatchValue applies patch to target as RFC 7396 describes.
func mergePatchValue(target, patch any) any {
	fields, ok := patch.(map[string]any)
	if !ok {
		return patch
	}

	out, ok := target.(map[string]any)
	if !ok {
		out = map[string]any{}
	}

	for k, v := range fields {
		if v == nil {
			delete(out, k)
		} else {
			out[k] = mergePatchValue(out[k], v)
		}
	}

	return out
}

// templateProperties returns the properties of the global or regional template
// ref names, writing the error when there is none.
func (h *Handler) templateProperties(w http.ResponseWriter, r *http.Request, project, ref string) (map[string]any, bool) {
	backend, ok := h.compute.(computedriver.GCPInstanceTemplates)
	if !ok {
		writeNotImplemented(w, paramSourceTemplate)
		return nil, false
	}

	tr := parseTemplateRef(project, ref)

	t, err := findTemplate(r.Context(), backend, tr.project, tr.region, tr.name)
	if cerrors.IsNotFound(err) {
		writeResourceNotFound(w, templatePath(tr.project, tr.region, tr.name))
		return nil, false
	}

	if err != nil {
		gcprest.WriteCErr(w, err)
		return nil, false
	}

	var spec struct {
		Properties map[string]any `json:"properties"`
	}

	// Numbers stay as written so large values survive the round trip.
	dec := json.NewDecoder(bytes.NewReader(t.Spec))
	dec.UseNumber()

	if err := dec.Decode(&spec); err != nil || spec.Properties == nil {
		spec.Properties = map[string]any{}
	}

	return spec.Properties, true
}
