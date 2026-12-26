package firestore

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// TTL configuration state. CloudEmu applies TTL synchronously, so an enabled
// ttlConfig reports ACTIVE immediately (real Firestore transitions through
// CREATING first).
const ttlStateActive = "ACTIVE"

// defaultFieldPath is the collection-group default field ("*"), whose index
// config every unconfigured field in the group inherits from.
const defaultFieldPath = "*"

// defaultCollectionGroup is the special collection group holding the database's
// default field indexing settings.
const defaultCollectionGroup = "__default__"

// parseFieldPath parses .../collectionGroups/{cg}/fields[/{fieldPath}] into p. A
// field path is a single URL segment (dots and the "*" wildcard do not split
// it). It returns false for any malformed shape.
func parseFieldPath(parts []string, p *adminPath) bool {
	const (
		collLen  = 7 // projects/p/databases/db/collectionGroups/cg/fields
		fieldLen = 8 // projects/p/databases/db/collectionGroups/cg/fields/{f}
		kind     = 6
	)

	if len(parts) != collLen && len(parts) != fieldLen {
		return false
	}

	if parts[kind] != segFields {
		return false
	}

	p.collGroup = parts[5]

	if len(parts) == collLen {
		p.isFieldColl = true
		return true
	}

	p.field = parts[7]

	return true
}

// fieldResourceName is the resource name of a field.
func fieldResourceName(g dbdriver.DocumentCollectionGroup, path string) string {
	return groupName(g) + "/fields/" + path
}

// serveFieldCollection handles the fields collection: GET (list). Fields have no
// create verb. They come into existence via patch.
func (h *AdminHandler) serveFieldCollection(w http.ResponseWriter, r *http.Request, p *adminPath) {
	if r.Method != http.MethodGet {
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		return
	}

	h.listFields(w, r, p)
}

// serveFieldResource handles a single field: GET and PATCH.
func (h *AdminHandler) serveFieldResource(w http.ResponseWriter, r *http.Request, p *adminPath) {
	switch r.Method {
	case http.MethodGet:
		h.getField(w, r, p)
	case http.MethodPatch:
		h.patchField(w, r, p)
	default:
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
	}
}

// getField implements FirestoreAdmin.GetField. A field that was never
// configured is not an error: it reports the ancestor (__default__) config it
// inherits.
func (h *AdminHandler) getField(w http.ResponseWriter, r *http.Request, p *adminPath) {
	rec, err := h.store().GetDocumentField(r.Context(), p.group(), p.field)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, renderField(rec))
}

// listFields implements FirestoreAdmin.ListFields for a collection group. Only
// fields with an explicit (non-default) configuration are stored, which matches
// the real API's default of listing fields that have been configured.
func (h *AdminHandler) listFields(w http.ResponseWriter, r *http.Request, p *adminPath) {
	fields, err := h.store().ListDocumentFields(r.Context(), p.group())
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	out := make([]map[string]any, 0, len(fields))
	for i := range fields {
		out = append(out, renderField(&fields[i]))
	}

	writeAdminList(w, r, segFields, out, jsonName, jsonIndexConfig, jsonTTLConfig)
}

// patchField implements FirestoreAdmin.UpdateField (an LRO). The database must
// exist. Fields named in updateMask (indexConfig / ttlConfig), or, absent a
// mask, every one present in the body, are applied. Clearing indexConfig
// reverts the field to the ancestor config; the operation resolves done:true
// with the updated Field.
func (h *AdminHandler) patchField(w http.ResponseWriter, r *http.Request, p *adminPath) {
	if !h.databaseExists(r.Context(), p.project, p.database) {
		gcprest.WriteCErr(w, cerrors.Newf(cerrors.NotFound, "database %q not found", p.database))
		return
	}

	body, ok := decodeAdminBody(w, r)
	if !ok {
		return
	}

	updated, err := h.store().UpdateDocumentField(r.Context(), p.group(), p.field, r.URL.Query()["updateMask"], body)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	metadata := map[string]any{
		keyType: "type.googleapis.com/google.firestore.admin.v1.FieldOperationMetadata",
		"field": fieldResourceName(updated.Group, updated.Path),
	}
	h.writeDoneOperationMeta(w, p.project, p.database, fieldAnyResponse(updated), metadata)
}

// renderField builds the JSON map for a Field resource. A field with no explicit
// indexConfig reports that it inherits the ancestor (__default__) config.
func renderField(rec *dbdriver.DocumentField) map[string]any {
	out := map[string]any{
		jsonName: fieldResourceName(rec.Group, rec.Path),
	}

	if rec.HasIndexConfig {
		idxs := make([]map[string]any, 0, len(rec.Indexes))
		for i := range rec.Indexes {
			idxs = append(idxs, renderFieldIndex(&rec.Indexes[i]))
		}

		out[jsonIndexConfig] = map[string]any{
			"indexes":            idxs,
			"usesAncestorConfig": false,
		}
	} else {
		ancestor := rec.Group
		ancestor.ID = defaultCollectionGroup

		out[jsonIndexConfig] = map[string]any{
			"usesAncestorConfig": true,
			"ancestorField":      fieldResourceName(ancestor, defaultFieldPath),
		}
	}

	if rec.TTLEnabled {
		out[jsonTTLConfig] = map[string]any{jsonState: ttlStateActive}
	}

	return out
}

// renderFieldIndex builds the JSON map for one Index embedded in a field's
// IndexConfig (no standalone name; state is READY since CloudEmu builds
// synchronously).
func renderFieldIndex(fi *dbdriver.DocumentFieldIndex) map[string]any {
	return map[string]any{
		jsonQueryScope: fi.QueryScope,
		jsonFields:     renderIndexFields(fi.Fields),
		jsonState:      indexStateReady,
	}
}

// fieldAnyResponse wraps a rendered field as an Operation response Any.
func fieldAnyResponse(rec *dbdriver.DocumentField) map[string]any {
	out := renderField(rec)
	out[keyType] = "type.googleapis.com/google.firestore.admin.v1.Field"

	return out
}
