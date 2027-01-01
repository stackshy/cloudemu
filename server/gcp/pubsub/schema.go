package pubsub

import (
	"net/http"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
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
	Schemas       []schema `json:"schemas,omitempty"`
	NextPageToken string   `json:"nextPageToken,omitempty"`
}

// schemaRequest is the body of schemas.validate, commit and rollback.
type schemaRequest struct {
	Schema     schema `json:"schema"`
	RevisionID string `json:"revisionId"`
}

// validateMessageRequest is POST schemas:validateMessage. Exactly one of Name
// (a stored schema) and Schema (an ad-hoc one) is set.
type validateMessageRequest struct {
	Name     string  `json:"name"`
	Schema   *schema `json:"schema"`
	Message  string  `json:"message"` // base64
	Encoding string  `json:"encoding"`
}

// serveSchemas routes /v1/projects/{p}/schemas[:validate|:validateMessage] and
// /v1/projects/{p}/schemas/{id}[:verb].
func (h *Handler) serveSchemas(w http.ResponseWriter, r *http.Request, parts []string, typeAction string) {
	if len(parts) == partsTypeOnly {
		h.serveSchemaCollection(w, r, typeAction)
		return
	}

	name, action := splitColon(parts[2])

	switch action {
	case verbGetIamPolicy, verbSetIamPolicy, verbTestIamPermissions:
		h.serveIam(w, r, resSchemas, name, action)
		return
	}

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

func (h *Handler) validateMessage(w http.ResponseWriter, r *http.Request) {
	var req validateMessageRequest
	if !decodeJSONLimit(w, r, &req, maxPublishBodyBytes) {
		return
	}

	msg := mqdriver.PubSubSchemaMessage{Name: req.Name, Message: req.Message, Encoding: req.Encoding}

	if req.Schema != nil {
		def := req.Schema.definition()
		msg.Schema = &def
	}

	if err := h.ps.ValidateSchemaMessage(r.Context(), &msg); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *schema) definition() mqdriver.PubSubSchemaDefinition {
	return mqdriver.PubSubSchemaDefinition{Type: s.Type, Definition: s.Definition}
}

func (h *Handler) validateSchema(w http.ResponseWriter, r *http.Request) {
	var req schemaRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	if err := h.ps.ValidateSchema(r.Context(), req.Schema.definition()); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func (h *Handler) createSchema(w http.ResponseWriter, r *http.Request) {
	var body schema
	if !decodeJSON(w, r, &body) {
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
	writeSchemas(w, r, schemas, err, func(s mqdriver.PubSubSchema) []string { return []string{s.Name} })
}

func (h *Handler) listSchemaRevisions(w http.ResponseWriter, r *http.Request, name string) {
	schemas, err := h.ps.ListSchemaRevisions(r.Context(), name)
	writeSchemas(w, r, schemas, err, func(s mqdriver.PubSubSchema) []string {
		return []string{pagination.IntPosition(^s.RevisionCreateTime.UnixNano()), s.RevisionID} // newest first
	})
}

// writeSchemas writes one page of schemas in the order of their positions.
func writeSchemas(
	w http.ResponseWriter, r *http.Request, schemas []mqdriver.PubSubSchema, err error,
	pos func(mqdriver.PubSubSchema) []string,
) {
	if err != nil {
		writeErr(w, err)
		return
	}

	sz, ok := pageSizeOrErr(w, r)
	if !ok {
		return
	}

	page, err := pagination.KeyedPage(schemas, pos, pagination.Ascending, r.URL.Query().Get("pageToken"), sz)
	if err != nil {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "invalid pageToken")
		return
	}

	full := r.URL.Query().Get("view") == schemaViewFull
	items := make([]schema, 0, len(page.Items))

	for i := range page.Items {
		items = append(items, toSchema(&page.Items[i], full))
	}

	writeJSON(w, http.StatusOK, listSchemasResponse{Schemas: items, NextPageToken: page.NextPageToken})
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
	if !decodeJSON(w, r, &req) {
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

// deleteSchemaRevision answers with the deleted revision. A revision never
// changes, so it is read first.
// https://cloud.google.com/pubsub/docs/delete-schema-revision
func (h *Handler) deleteSchemaRevision(w http.ResponseWriter, r *http.Request, name string) {
	revisionID := r.URL.Query().Get("revisionId")

	id, named, _ := strings.Cut(name, "@")
	if named == "" {
		named = revisionID
	}

	// A missing revision is reported by the delete below, in its own words.
	deleted, readErr := h.ps.GetSchema(r.Context(), id+"@"+named)
	if readErr != nil && !cerrors.IsNotFound(readErr) {
		writeErr(w, readErr)
		return
	}

	if _, err := h.ps.DeleteSchemaRevision(r.Context(), name, revisionID); err != nil {
		writeErr(w, err)
		return
	}

	// The revision is gone, so a read that did not find it must not turn the
	// answer into a 404. Only its name and ID are known then.
	if readErr != nil {
		path, _, _ := strings.Cut(strings.TrimSuffix(r.URL.Path, ":"+verbDeleteRevision), "@")
		writeJSON(w, http.StatusOK, schema{Name: strings.TrimPrefix(path, "/v1/"), RevisionID: named})

		return
	}

	writeSchema(w, deleted, nil)
}
