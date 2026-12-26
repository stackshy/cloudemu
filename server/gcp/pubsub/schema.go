package pubsub

import (
	"fmt"
	"hash/crc32"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/projectctx"
)

const (
	schemaTypeAvro     = "AVRO"
	schemaTypeProtobuf = "PROTOCOL_BUFFER"
	schemaViewBasic    = "BASIC"
	schemaViewFull     = "FULL"

	verbValidate        = "validate"
	verbValidateMessage = "validateMessage"
	verbCommit          = "commit"
	verbListRevisions   = "listRevisions"
	verbRollback        = "rollback"
	verbDeleteRevision  = "deleteRevision"
)

// schemaRevision is one committed revision of a schema.
type schemaRevision struct {
	id         string
	seq        int // position in the schema's history, counting deleted revisions
	typ        string
	definition string
	createTime time.Time
}

// schemaState is a schema and its revision history; the last entry is current.
type schemaState struct {
	revisions []schemaRevision
	counter   int
	// deleted maps a deleted revision's id to its seq: a topic's revision range
	// may still name it.
	deleted map[string]int
	iam     *iamPolicy
}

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
			h.deleteSchema(w, project, name)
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
		validateSchema(w, r)
	case typeAction == verbValidateMessage && r.Method == http.MethodPost:
		h.validateMessage(w, r, project)
	case typeAction == "" && r.Method == http.MethodPost:
		h.createSchema(w, r, project)
	case typeAction == "" && r.Method == http.MethodGet:
		h.listSchemas(w, r, project)
	default:
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
	}
}

// validateSchemaBody checks a schema's type and definition and returns the
// INVALID_ARGUMENT message, or "" when it is acceptable.
func validateSchemaBody(s *schema) string {
	def := strings.TrimSpace(s.Definition)
	if def == "" {
		return "Schema definition must not be empty."
	}

	switch s.Type {
	case schemaTypeAvro:
		if _, err := parseAvro(def); err != nil {
			return "Invalid Avro schema: " + err.Error()
		}
	case schemaTypeProtobuf:
		if !strings.Contains(def, "message") {
			return "Invalid protocol buffer schema: no message definition found."
		}
	default:
		return "Schema type must be one of AVRO or PROTOCOL_BUFFER."
	}

	return ""
}

func validateSchema(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Schema schema `json:"schema"`
	}

	if !decodeJSON(w, r, &req) {
		return
	}

	if msg := validateSchemaBody(&req.Schema); msg != "" {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, msg)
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

	if msg := validateSchemaBody(&body); msg != "" {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, msg)
		return
	}

	key := h.keyFor(project, id)

	h.mu.Lock()
	if _, exists := h.schemas[key]; exists {
		h.mu.Unlock()
		writeError(w, http.StatusConflict, reasonAlreadyExists, "schema "+id+" already exists")

		return
	}

	st := &schemaState{}
	rev := st.addRevision(h.now(), key, body.Type, body.Definition)
	h.schemas[key] = st
	h.mu.Unlock()

	writeJSON(w, http.StatusOK, schemaJSON(project, id, &rev, true))
}

// addRevision appends a revision and returns it. The caller holds h.mu.
func (st *schemaState) addRevision(now time.Time, key, typ, def string) schemaRevision {
	st.counter++
	rev := schemaRevision{
		id:         fmt.Sprintf("%08x", crc32.ChecksumIEEE([]byte(fmt.Sprintf("%s/%d", key, st.counter)))),
		seq:        st.counter,
		typ:        typ,
		definition: def,
		createTime: now,
	}
	st.revisions = append(st.revisions, rev)

	return rev
}

func schemaJSON(project, id string, rev *schemaRevision, full bool) schema {
	s := schema{
		Name:               "projects/" + project + "/schemas/" + id,
		Type:               rev.typ,
		RevisionID:         rev.id,
		RevisionCreateTime: rev.createTime.Format(time.RFC3339Nano),
	}
	if full {
		s.Definition = rev.definition
	}

	return s
}

// lookupRevision resolves name, which may carry an @revisionId suffix, to the
// schema and the addressed revision (the current one without a suffix). The
// caller holds h.mu.
func (h *Handler) lookupRevision(project, name string) (id string, st *schemaState, idx int, ok bool) {
	id, revID, _ := strings.Cut(name, "@")

	st, ok = h.schemas[h.keyFor(project, id)]
	if !ok {
		return id, nil, 0, false
	}

	if revID == "" {
		return id, st, len(st.revisions) - 1, true
	}

	for i := range st.revisions {
		if st.revisions[i].id == revID {
			return id, st, i, true
		}
	}

	return id, st, 0, false
}

func (h *Handler) getSchema(w http.ResponseWriter, r *http.Request, project, name string) {
	h.mu.RLock()
	id, st, idx, ok := h.lookupRevision(project, name)

	var out schema
	if ok {
		out = schemaJSON(project, id, &st.revisions[idx], r.URL.Query().Get("view") != schemaViewBasic)
	}
	h.mu.RUnlock()

	if !ok {
		writeError(w, http.StatusNotFound, reasonNotFound, "schema "+name+" not found")
		return
	}

	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) listSchemas(w http.ResponseWriter, r *http.Request, project string) {
	full := r.URL.Query().Get("view") == schemaViewFull

	h.mu.RLock()
	items := make([]schema, 0, len(h.schemas))

	for key, st := range h.schemas {
		if p, id, _ := projectctx.Split(key); p == project {
			items = append(items, schemaJSON(project, id, &st.revisions[len(st.revisions)-1], full))
		}
	}
	h.mu.RUnlock()

	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })

	page, ok := pageOf(w, r, items)
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, listSchemasResponse{Schemas: page.Items, NextPageToken: page.NextPageToken})
}

func (h *Handler) deleteSchema(w http.ResponseWriter, project, name string) {
	key := h.keyFor(project, name)

	h.mu.Lock()
	_, ok := h.schemas[key]
	delete(h.schemas, key)

	if ok {
		h.markSchemaDeletedLocked(project, name)
	}
	h.mu.Unlock()

	if !ok {
		writeError(w, http.StatusNotFound, reasonNotFound, "schema "+name+" not found")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func (h *Handler) commitSchema(w http.ResponseWriter, r *http.Request, project, name string) {
	var req struct {
		Schema schema `json:"schema"`
	}

	if !decodeJSON(w, r, &req) {
		return
	}

	if msg := validateSchemaBody(&req.Schema); msg != "" {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, msg)
		return
	}

	key := h.keyFor(project, name)

	h.mu.Lock()

	st, ok := h.schemas[key]
	if !ok {
		h.mu.Unlock()
		writeError(w, http.StatusNotFound, reasonNotFound, "schema "+name+" not found")

		return
	}

	if cur := st.revisions[len(st.revisions)-1]; cur.typ != req.Schema.Type {
		h.mu.Unlock()
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "The type of a schema cannot be changed by a commit.")

		return
	}

	rev := st.addRevision(h.now(), key, req.Schema.Type, req.Schema.Definition)
	h.mu.Unlock()

	writeJSON(w, http.StatusOK, schemaJSON(project, name, &rev, true))
}

func (h *Handler) listSchemaRevisions(w http.ResponseWriter, r *http.Request, project, name string) {
	full := r.URL.Query().Get("view") == schemaViewFull

	h.mu.RLock()
	st, ok := h.schemas[h.keyFor(project, name)]

	var items []schema

	if ok {
		for i := len(st.revisions) - 1; i >= 0; i-- {
			items = append(items, schemaJSON(project, name, &st.revisions[i], full))
		}
	}
	h.mu.RUnlock()

	if !ok {
		writeError(w, http.StatusNotFound, reasonNotFound, "schema "+name+" not found")
		return
	}

	page, ok := pageOf(w, r, items)
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, listSchemasResponse{Schemas: page.Items, NextPageToken: page.NextPageToken})
}

// rollbackSchema creates a new revision copying the named earlier revision.
func (h *Handler) rollbackSchema(w http.ResponseWriter, r *http.Request, project, name string) {
	var req schemaEnvelope

	if !decodeJSON(w, r, &req) {
		return
	}

	if req.RevisionID == "" {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument,
			"revisionId is required: it must name the revision of schema "+name+" to roll back to")

		return
	}

	key := h.keyFor(project, name)

	h.mu.Lock()

	_, st, idx, ok := h.lookupRevision(project, name+"@"+req.RevisionID)
	if !ok {
		h.mu.Unlock()
		writeError(w, http.StatusNotFound, reasonNotFound, "schema revision "+name+"@"+req.RevisionID+" not found")

		return
	}

	src := st.revisions[idx]
	rev := st.addRevision(h.now(), key, src.typ, src.definition)
	h.mu.Unlock()

	writeJSON(w, http.StatusOK, schemaJSON(project, name, &rev, true))
}

// deleteSchemaRevision removes the revision named by schema@revisionId, or by
// the deprecated revisionId parameter when the name carries none. The only
// remaining revision cannot be deleted (delete the schema instead).
func (h *Handler) deleteSchemaRevision(w http.ResponseWriter, r *http.Request, project, name string) {
	id, revID, _ := strings.Cut(name, "@")
	if revID == "" {
		revID = r.URL.Query().Get("revisionId")
	}

	if revID == "" {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument,
			"Invalid schema revision name "+name+": it must include a revision ID, such as "+id+"@c7cfa2a8")

		return
	}

	h.mu.Lock()

	_, st, idx, ok := h.lookupRevision(project, id+"@"+revID)
	if !ok {
		h.mu.Unlock()
		writeError(w, http.StatusNotFound, reasonNotFound, "schema revision "+id+"@"+revID+" not found")

		return
	}

	if len(st.revisions) == 1 {
		h.mu.Unlock()
		writeError(w, http.StatusBadRequest, reasonFailedPrecondition,
			"cannot delete the only revision of a schema; delete the schema instead")

		return
	}

	if st.deleted == nil {
		st.deleted = make(map[string]int)
	}

	deleted := st.revisions[idx]
	st.deleted[revID] = deleted.seq
	st.revisions = append(st.revisions[:idx], st.revisions[idx+1:]...)
	h.mu.Unlock()

	writeJSON(w, http.StatusOK, schemaJSON(project, id, &deleted, true))
}

type wireSchema struct {
	Revisions []wireSchemaRevision `json:"revisions"`
	Counter   int                  `json:"counter"`
	Deleted   map[string]int       `json:"deleted,omitempty"`
	IAM       *iamPolicy           `json:"iam,omitempty"`
}

type wireSchemaRevision struct {
	ID         string    `json:"id"`
	Seq        int       `json:"seq,omitempty"`
	Type       string    `json:"type"`
	Definition string    `json:"definition"`
	CreateTime time.Time `json:"createTime"`
}

func exportSchemas(src map[string]*schemaState) map[string]*wireSchema {
	keys := make([]string, 0, len(src))
	for k := range src {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	out := make(map[string]*wireSchema, len(src))

	for _, k := range keys {
		ws := &wireSchema{Counter: src[k].counter, Deleted: src[k].deleted, IAM: src[k].iam}
		for _, rv := range src[k].revisions {
			ws.Revisions = append(ws.Revisions, wireSchemaRevision{
				ID: rv.id, Seq: rv.seq, Type: rv.typ, Definition: rv.definition, CreateTime: rv.createTime,
			})
		}

		out[k] = ws
	}

	return out
}

func importSchemas(src map[string]*wireSchema) map[string]*schemaState {
	out := make(map[string]*schemaState, len(src))

	for k, ws := range src {
		st := &schemaState{counter: ws.Counter, deleted: ws.Deleted, iam: ws.IAM}

		for i, rv := range ws.Revisions {
			// State saved before revisions carried a seq is in commit order.
			seq := rv.Seq
			if seq == 0 {
				seq = i + 1
			}

			st.revisions = append(st.revisions, schemaRevision{
				id: rv.ID, seq: seq, typ: rv.Type, definition: rv.Definition, createTime: rv.CreateTime,
			})
		}

		if len(st.revisions) > 0 {
			out[k] = st
		}
	}

	return out
}
