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

// fieldRef is the field the path addresses.
func (p *adminPath) fieldRef() dbdriver.FirestoreFieldRef {
	return dbdriver.FirestoreFieldRef{Project: p.project, Database: p.database, CollectionGroup: p.collGroup, FieldPath: p.field}
}

// serveFieldCollection handles the fields collection: GET (list). Fields have no
// create verb. They come into existence via patch.
func (h *AdminHandler) serveFieldCollection(w http.ResponseWriter, r *http.Request, p *adminPath) {
	if r.Method != http.MethodGet {
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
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
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
	}
}

// getField implements FirestoreAdmin.GetField. A field with no configuration of
// its own is not an error: real Firestore shows that it inherits the ancestor
// (__default__) config.
func (h *AdminHandler) getField(w http.ResponseWriter, r *http.Request, p *adminPath) {
	field, err := h.admin().GetFirestoreField(r.Context(), p.fieldRef())
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, renderField(field))
}

// listFields implements FirestoreAdmin.ListFields for a collection group. Only
// configured fields are listed, the real API's default.
func (h *AdminHandler) listFields(w http.ResponseWriter, r *http.Request, p *adminPath) {
	fields, err := h.admin().ListFirestoreFields(r.Context(), p.project, p.database, p.collGroup)
	if out, ok := renderAll(w, fields, err, renderField); ok {
		writeFilteredList(w, r, segFields, out, keyName, "indexConfig", "ttlConfig")
	}
}

// patchField implements FirestoreAdmin.UpdateField (an LRO). The database must
// exist. Fields named in updateMask (indexConfig / ttlConfig), or, absent a
// mask, every one present in the body, are applied. Clearing indexConfig
// reverts the field to the ancestor config; the operation resolves done:true
// with the updated Field.
func (h *AdminHandler) patchField(w http.ResponseWriter, r *http.Request, p *adminPath) {
	body, ok := decodeAdminBody(w, r)
	if !ok {
		return
	}

	update, err := fieldUpdate(body, splitMask(r.URL.Query().Get("updateMask")))
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	field, err := h.admin().UpdateFirestoreField(r.Context(), p.fieldRef(), update)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writeOperation(w, r, renderField(field), typeField)
}

// fieldUpdate is the change a patch body asks for, guided by mask, or by the
// fields present without one.
func fieldUpdate(body map[string]any, mask map[string]bool) (dbdriver.FirestoreFieldUpdate, error) {
	u := dbdriver.FirestoreFieldUpdate{Paths: maskPaths(mask)}

	indexConfig, err := messageField(body, "indexConfig", "IndexConfig")
	if err != nil {
		return u, err
	}

	ttlConfig, err := messageField(body, "ttlConfig", "TtlConfig")
	if err != nil {
		return u, err
	}

	if maskWants(mask, "indexConfig", body) {
		indexes, err := parseFieldIndexes(indexConfig["indexes"])
		if err != nil {
			return u, err
		}

		u.SetIndexConfig, u.ClearIndexConfig, u.Indexes = true, indexConfig == nil, indexes
	}

	if maskWants(mask, "ttlConfig", body) {
		enabled := ttlConfig != nil
		u.TTLEnabled = &enabled
	}

	return u, nil
}

// messageField decodes the message-typed Field property key of body, nil when it
// is absent or null. Proto3 JSON maps a message to an object, so any other value
// does not decode, whether or not a mask names it.
func messageField(body map[string]any, key, message string) (map[string]any, error) {
	raw := body[key]
	if raw == nil {
		return nil, nil
	}

	cfg, ok := raw.(map[string]any)
	if !ok {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value at 'field.%s' (google.firestore.admin.v1.Field.%s), %s", key, message, jsonText(raw))
	}

	return cfg, nil
}

// parseFieldIndexes normalizes the indexes array of a field's IndexConfig. Each
// entry is an Index with its own queryScope and ordered/array fields.
func parseFieldIndexes(raw any) ([]dbdriver.FirestoreFieldIndex, error) {
	list, ok := raw.([]any)
	if !ok {
		return nil, nil
	}

	out := make([]dbdriver.FirestoreFieldIndex, 0, len(list))

	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, cerrors.New(cerrors.InvalidArgument, "invalid index config index")
		}

		fi := dbdriver.FirestoreFieldIndex{}

		if rawScope, present := m[keyQueryScope]; present {
			v, err := enumValue(rawScope, keyQueryScope)
			if err != nil {
				return nil, err
			}

			fi.QueryScope = v
		}

		fields, err := parseIndexFields(m[segFields])
		if err != nil {
			return nil, err
		}

		fi.Fields = fields
		out = append(out, fi)
	}

	return out, nil
}

// renderField builds the JSON map for a Field resource. A field with no explicit
// indexConfig reports that it inherits the ancestor (__default__) config.
func renderField(field *dbdriver.FirestoreField) map[string]any {
	out := map[string]any{
		keyName: field.Name(),
	}

	if field.HasIndexConfig {
		idxs := make([]map[string]any, 0, len(field.Indexes))
		for i := range field.Indexes {
			idxs = append(idxs, renderFieldIndex(&field.Indexes[i]))
		}

		out["indexConfig"] = map[string]any{
			"indexes":            idxs,
			"usesAncestorConfig": false,
		}
	} else {
		ancestor := field.FirestoreFieldRef
		ancestor.CollectionGroup, ancestor.FieldPath = defaultCollectionGroup, defaultFieldPath

		out["indexConfig"] = map[string]any{
			"usesAncestorConfig": true,
			"ancestorField":      ancestor.Name(),
		}
	}

	if field.TTLEnabled {
		out["ttlConfig"] = map[string]any{keyState: ttlStateActive}
	}

	return out
}

// renderFieldIndex builds the JSON map for one Index embedded in a field's
// IndexConfig (no standalone name; state is READY since CloudEmu builds
// synchronously).
func renderFieldIndex(fi *dbdriver.FirestoreFieldIndex) map[string]any {
	return map[string]any{
		keyQueryScope: fi.QueryScope,
		segFields:     renderIndexFields(fi.Fields),
		keyState:      indexStateReady,
	}
}
