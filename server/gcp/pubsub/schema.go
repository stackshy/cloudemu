package pubsub

import (
	"net/http"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

const (
	schemaViewBasic = "BASIC"
	schemaViewFull  = "FULL"

	verbValidate        = "validate"
	verbValidateMessage = "validateMessage"
	verbCommit          = "commit"
	verbListRevisions   = "listRevisions"
	verbRollback        = "rollback"
	verbDeleteRevision  = "deleteRevision"
)

// schema is the Pub/Sub Schema resource shape.
type schema struct {
	Name               string `json:"name,omitempty"`
	Type               string `json:"type,omitempty"`
	Definition         string `json:"definition,omitempty"`
	RevisionID         string `json:"revisionId,omitempty"`
	RevisionCreateTime string `json:"revisionCreateTime,omitempty"`
}

type listSchemasResponse struct {
	Schemas       []schema `json:"schemas"`
	NextPageToken string   `json:"nextPageToken,omitempty"`
}

// schemaRequest is the body of schemas.validate, commit and rollback.
type schemaRequest struct {
	Schema     schema `json:"schema"`
	RevisionID string `json:"revisionId"`
}

// validateMessageRequest is the body of schemas.validateMessage: Name is a
// stored schema, Schema one sent along.
type validateMessageRequest struct {
	Name     string `json:"name"`
	Schema   schema `json:"schema"`
	Message  []byte `json:"message"`
	Encoding string `json:"encoding"`
}

// serveSchemas routes /v1/projects/{p}/schemas[:validate|:validateMessage] and
// /v1/projects/{p}/schemas/{id}[:verb].
func (h *Handler) serveSchemas(w http.ResponseWriter, r *http.Request, parts []string, typeAction string) {
	if len(parts) == partsTypeOnly {
		h.serveSchemaCollection(w, r, typeAction)
		return
	}

	name, action := splitColon(parts[2])

	switch r.Method {
	case http.MethodGet:
		switch action {
		case "":
			h.getSchema(w, r, name)
		case verbListRevisions:
			h.listSchemaRevisions(w, r, name)
		default:
			writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
		}
	case http.MethodPost:
		h.servePostSchemaVerb(w, r, name, action)
	case http.MethodDelete:
		switch action {
		case "":
			h.deleteSchema(w, r, name)
		case verbDeleteRevision:
			h.deleteSchemaRevision(w, r, name)
		default:
			writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
		}
	default:
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) servePostSchemaVerb(w http.ResponseWriter, r *http.Request, name, action string) {
	switch action {
	case verbCommit:
		h.commitSchema(w, r, name)
	case verbRollback:
		h.rollbackSchema(w, r, name)
	default:
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) serveSchemaCollection(w http.ResponseWriter, r *http.Request, typeAction string) {
	switch {
	case typeAction == verbValidate && r.Method == http.MethodPost:
		h.validateSchema(w, r)
	case typeAction == verbValidateMessage && r.Method == http.MethodPost:
		h.validateMessage(w, r)
	case typeAction == "" && r.Method == http.MethodPost:
		h.createSchema(w, r)
	case typeAction == "" && r.Method == http.MethodGet:
		h.listSchemas(w, r)
	default:
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
	}
}

func (s *schema) definition() mqdriver.PubSubSchemaDefinition {
	return mqdriver.PubSubSchemaDefinition{Type: s.Type, Definition: s.Definition}
}

func (h *Handler) validateSchema(w http.ResponseWriter, r *http.Request) {
	var req schemaRequest
	if !normalizeEnums(w, r, schemaRequestEnums) || !decodeJSON(w, r, &req) {
		return
	}

	if err := h.ps.ValidateSchema(r.Context(), req.Schema.definition()); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func (h *Handler) validateMessage(w http.ResponseWriter, r *http.Request) {
	var req validateMessageRequest
	if !normalizeEnums(w, r, validateMessageEnums) || !decodeJSON(w, r, &req) {
		return
	}

	err := h.ps.ValidateMessage(r.Context(), mqdriver.PubSubMessageValidation{
		Schema: req.Name, Definition: req.Schema.definition(), Message: req.Message, Encoding: req.Encoding,
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func (h *Handler) createSchema(w http.ResponseWriter, r *http.Request) {
	var body schema
	if !normalizeEnums(w, r, schemaEnums) || !decodeJSON(w, r, &body) {
		return
	}

	id := r.URL.Query().Get("schemaId")
	if id == "" {
		id = shortName(body.Name)
	}

	s, err := h.ps.CreateSchema(r.Context(), id, body.definition())
	writeSchema(w, s, err)
}

func writeSchema(w http.ResponseWriter, s *mqdriver.PubSubSchema, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toSchema(s, true))
}

func toSchema(s *mqdriver.PubSubSchema, full bool) schema {
	out := schema{
		Name:               "projects/" + s.Project + "/schemas/" + s.Name,
		Type:               s.Type,
		RevisionID:         s.RevisionID,
		RevisionCreateTime: s.RevisionCreateTime.Format(time.RFC3339Nano),
	}
	if full {
		out.Definition = s.Definition
	}

	return out
}

func (h *Handler) getSchema(w http.ResponseWriter, r *http.Request, name string) {
	s, err := h.ps.GetSchema(r.Context(), name)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toSchema(s, r.URL.Query().Get("view") != schemaViewBasic))
}

func (h *Handler) listSchemas(w http.ResponseWriter, r *http.Request) {
	schemas, err := h.ps.ListSchemas(r.Context())
	writeSchemas(w, r, schemas, err)
}

func (h *Handler) listSchemaRevisions(w http.ResponseWriter, r *http.Request, name string) {
	schemas, err := h.ps.ListSchemaRevisions(r.Context(), name)
	writeSchemas(w, r, schemas, err)
}

// writeSchemas writes one page of schemas in the order given.
func writeSchemas(w http.ResponseWriter, r *http.Request, schemas []mqdriver.PubSubSchema, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}

	full := r.URL.Query().Get("view") == schemaViewFull
	items := make([]schema, 0, len(schemas))

	for i := range schemas {
		items = append(items, toSchema(&schemas[i], full))
	}

	page, err := pagination.Paginate(items, r.URL.Query().Get("pageToken"), pageSize(r))
	if err != nil {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "invalid pageToken")
		return
	}

	writeJSON(w, http.StatusOK, listSchemasResponse{Schemas: page.Items, NextPageToken: page.NextPageToken})
}

func (h *Handler) deleteSchema(w http.ResponseWriter, r *http.Request, name string) {
	if err := h.ps.DeleteSchema(r.Context(), name); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func (h *Handler) commitSchema(w http.ResponseWriter, r *http.Request, name string) {
	var req schemaRequest
	if !normalizeEnums(w, r, schemaRequestEnums) || !decodeJSON(w, r, &req) {
		return
	}

	s, err := h.ps.CommitSchema(r.Context(), name, req.Schema.definition())
	writeSchema(w, s, err)
}

func (h *Handler) rollbackSchema(w http.ResponseWriter, r *http.Request, name string) {
	var req schemaRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	s, err := h.ps.RollbackSchema(r.Context(), name, req.RevisionID)
	writeSchema(w, s, err)
}

func (h *Handler) deleteSchemaRevision(w http.ResponseWriter, r *http.Request, name string) {
	s, err := h.ps.DeleteSchemaRevision(r.Context(), name, r.URL.Query().Get("revisionId"))
	writeSchema(w, s, err)
}
