package pubsub

import (
	"net/http"
	"time"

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

type schemaEnvelope struct {
	Schema     schema `json:"schema"`
	RevisionID string `json:"revisionId"`
}

// serveSchemas routes /v1/projects/{p}/schemas[:validate|:validateMessage] and
// /v1/projects/{p}/schemas/{id}[:verb].
func (h *Handler) serveSchemas(w http.ResponseWriter, r *http.Request, project string, parts []string, typeAction string) {
	if len(parts) == partsTypeOnly {
		h.serveSchemaCollection(w, r, project, typeAction)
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
			h.getSchema(w, r, project, name)
		case verbListRevisions:
			h.listSchemaRevisions(w, r, project, name)
		default:
			writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
		}
	case http.MethodPost:
		h.servePostSchemaVerb(w, r, project, name, action)
	case http.MethodDelete:
		switch action {
		case "":
			h.deleteSchema(w, r, project, name)
		case verbDeleteRevision:
			h.deleteSchemaRevision(w, r, project, name)
		default:
			writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
		}
	default:
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) servePostSchemaVerb(w http.ResponseWriter, r *http.Request, project, name, action string) {
	switch action {
	case verbCommit:
		h.commitSchema(w, r, project, name)
	case verbRollback:
		h.rollbackSchema(w, r, project, name)
	default:
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) serveSchemaCollection(w http.ResponseWriter, r *http.Request, project, typeAction string) {
	switch {
	case typeAction == verbValidate && r.Method == http.MethodPost:
		h.validateSchema(w, r)
	case typeAction == verbValidateMessage && r.Method == http.MethodPost:
		h.validateMessage(w, r)
	case typeAction == "" && r.Method == http.MethodPost:
		h.createSchema(w, r, project)
	case typeAction == "" && r.Method == http.MethodGet:
		h.listSchemas(w, r, project)
	default:
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) validateSchema(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Schema schema `json:"schema"`
	}

	if !decodeJSON(w, r, &req) {
		return
	}

	x, err := h.gcpExtras()
	if err == nil {
		err = x.ValidateSchema(req.Schema.Type, req.Schema.Definition)
	}

	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func (h *Handler) createSchema(w http.ResponseWriter, r *http.Request, project string) {
	var body schema
	if !decodeJSON(w, r, &body) {
		return
	}

	id := r.URL.Query().Get("schemaId")
	if id == "" {
		id = shortName(body.Name)
	}

	if rejectBadID(w, "schema", id) {
		return
	}

	h.writeSchema(w, project, true, func(x mqdriver.GCPSchemas) (*mqdriver.GCPSchema, error) {
		return x.CreateSchema(r.Context(), id, body.Type, body.Definition)
	})
}

// writeSchema answers with the schema revision that call returns, with its
// definition when full is set.
func (h *Handler) writeSchema(
	w http.ResponseWriter, project string, full bool, call func(x mqdriver.GCPSchemas) (*mqdriver.GCPSchema, error),
) {
	x, err := h.gcpExtras()
	if err != nil {
		writeErr(w, err)
		return
	}

	s, err := call(x)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, schemaJSON(project, s, full))
}

func schemaJSON(project string, s *mqdriver.GCPSchema, full bool) schema {
	out := schema{
		Name:               "projects/" + project + "/schemas/" + s.ID,
		Type:               s.Type,
		RevisionID:         s.RevisionID,
		RevisionCreateTime: s.RevisionCreateTime.Format(time.RFC3339Nano),
	}
	if full {
		out.Definition = s.Definition
	}

	return out
}

func (h *Handler) getSchema(w http.ResponseWriter, r *http.Request, project, name string) {
	full := r.URL.Query().Get("view") != schemaViewBasic

	h.writeSchema(w, project, full, func(x mqdriver.GCPSchemas) (*mqdriver.GCPSchema, error) {
		return x.GetSchema(r.Context(), name)
	})
}

func (h *Handler) listSchemas(w http.ResponseWriter, r *http.Request, project string) {
	h.writeSchemaPage(w, r, project, func(x mqdriver.GCPSchemas) ([]mqdriver.GCPSchema, error) {
		return x.ListSchemas(r.Context())
	})
}

// writeSchemaPage answers with the page the request asks for of the schema
// revisions that call returns.
func (h *Handler) writeSchemaPage(
	w http.ResponseWriter, r *http.Request, project string,
	call func(x mqdriver.GCPSchemas) ([]mqdriver.GCPSchema, error),
) {
	x, err := h.gcpExtras()
	if err != nil {
		writeErr(w, err)
		return
	}

	revisions, err := call(x)
	if err != nil {
		writeErr(w, err)
		return
	}

	full := r.URL.Query().Get("view") == schemaViewFull
	items := make([]schema, 0, len(revisions))

	for i := range revisions {
		items = append(items, schemaJSON(project, &revisions[i], full))
	}

	page, ok := pageOf(w, r, items)
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, listSchemasResponse{Schemas: page.Items, NextPageToken: page.NextPageToken})
}

func (h *Handler) deleteSchema(w http.ResponseWriter, r *http.Request, project, name string) {
	if err := h.dropSchema(r, project, name); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

// dropSchema deletes a schema and repoints the topics that used it, as one step
// for a concurrent publish.
func (h *Handler) dropSchema(r *http.Request, project, name string) error {
	x, err := h.gcpExtras()
	if err != nil {
		return err
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if err := x.DeleteSchema(r.Context(), name); err != nil {
		return err
	}

	h.markSchemaDeletedLocked(project, name)

	return nil
}

func (h *Handler) commitSchema(w http.ResponseWriter, r *http.Request, project, name string) {
	var req struct {
		Schema schema `json:"schema"`
	}

	if !decodeJSON(w, r, &req) {
		return
	}

	h.writeSchema(w, project, true, func(x mqdriver.GCPSchemas) (*mqdriver.GCPSchema, error) {
		return x.CommitSchema(r.Context(), name, req.Schema.Type, req.Schema.Definition)
	})
}

func (h *Handler) listSchemaRevisions(w http.ResponseWriter, r *http.Request, project, name string) {
	h.writeSchemaPage(w, r, project, func(x mqdriver.GCPSchemas) ([]mqdriver.GCPSchema, error) {
		return x.ListSchemaRevisions(r.Context(), name)
	})
}

// rollbackSchema creates a new revision copying the named earlier revision.
func (h *Handler) rollbackSchema(w http.ResponseWriter, r *http.Request, project, name string) {
	var req schemaEnvelope

	if !decodeJSON(w, r, &req) {
		return
	}

	h.writeSchema(w, project, true, func(x mqdriver.GCPSchemas) (*mqdriver.GCPSchema, error) {
		return x.RollbackSchema(r.Context(), name, req.RevisionID)
	})
}

// deleteSchemaRevision removes the revision named by schema@revisionId, or by
// the deprecated revisionId parameter when the name carries none.
func (h *Handler) deleteSchemaRevision(w http.ResponseWriter, r *http.Request, project, name string) {
	h.writeSchema(w, project, true, func(x mqdriver.GCPSchemas) (*mqdriver.GCPSchema, error) {
		return x.DeleteSchemaRevision(r.Context(), name, r.URL.Query().Get("revisionId"))
	})
}
