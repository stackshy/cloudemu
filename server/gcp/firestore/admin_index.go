package firestore

import (
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

const indexStateReady = "READY"

// parseIndexPath parses .../collectionGroups/{cg}/indexes[/{i}] into p. It
// returns false for any malformed shape.
func parseIndexPath(parts []string, p *adminPath) bool {
	const (
		collLen  = 7 // projects/p/databases/db/collectionGroups/cg/indexes
		indexLen = 8 // projects/p/databases/db/collectionGroups/cg/indexes/{i}
		idxKind  = 6
	)

	if len(parts) != collLen && len(parts) != indexLen {
		return false
	}

	if parts[idxKind] != segIndexes {
		return false
	}

	p.collGroup = parts[5]

	if len(parts) == collLen {
		p.isIndexColl = true
		return true
	}

	p.index = parts[7]

	return true
}

// serveIndexCollection handles the indexes collection: POST (create) and GET
// (list).
func (h *AdminHandler) serveIndexCollection(w http.ResponseWriter, r *http.Request, p *adminPath) {
	switch r.Method {
	case http.MethodPost:
		h.createIndex(w, r, p)
	case http.MethodGet:
		h.listIndexes(w, r, p)
	default:
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
	}
}

// serveIndexResource handles a single index: GET and DELETE.
func (h *AdminHandler) serveIndexResource(w http.ResponseWriter, r *http.Request, p *adminPath) {
	switch r.Method {
	case http.MethodGet:
		h.getIndex(w, r, p)
	case http.MethodDelete:
		h.deleteIndex(w, r, p)
	default:
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
	}
}

// indexName is the resource name of the index the path addresses.
func (p *adminPath) indexName() string {
	i := dbdriver.FirestoreIndex{Project: p.project, Database: p.database, CollectionGroup: p.collGroup, IndexID: p.index}

	return i.Name()
}

// createIndex implements FirestoreAdmin.CreateIndex (an LRO). The database must
// exist. The generated index id is returned via the operation's Index response.
func (h *AdminHandler) createIndex(w http.ResponseWriter, r *http.Request, p *adminPath) {
	body, ok := decodeAdminBody(w, r)
	if !ok {
		return
	}

	index, err := indexOf(p, body)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	created, err := h.admin().CreateFirestoreIndex(r.Context(), index)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writeOperation(w, r, renderIndex(created), typeIndex)
}

// getIndex implements FirestoreAdmin.GetIndex.
func (h *AdminHandler) getIndex(w http.ResponseWriter, r *http.Request, p *adminPath) {
	index, err := h.admin().GetFirestoreIndex(r.Context(), p.indexName())
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, renderIndex(index))
}

// listIndexes implements FirestoreAdmin.ListIndexes for a collection group; the
// group "-" stands for all of them (gcloud).
func (h *AdminHandler) listIndexes(w http.ResponseWriter, r *http.Request, p *adminPath) {
	indexes, err := h.admin().ListFirestoreIndexes(r.Context(), p.project, p.database, p.collGroup)
	if out, ok := renderAll(w, indexes, err, renderIndex); ok {
		writeFilteredList(w, r, segIndexes, out, keyName, keyQueryScope, dbdriver.FirestoreFieldAPIScope, segFields, keyState)
	}
}

// deleteIndex implements FirestoreAdmin.DeleteIndex. Real DeleteIndex returns an
// empty body (google.protobuf.Empty), not an operation.
func (h *AdminHandler) deleteIndex(w http.ResponseWriter, r *http.Request, p *adminPath) {
	if err := h.admin().DeleteFirestoreIndex(r.Context(), p.indexName()); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, map[string]any{})
}

// indexOf is the index a create body asks for. A JSON null is an unset field.
func indexOf(p *adminPath, body map[string]any) (dbdriver.FirestoreIndex, error) {
	index := dbdriver.FirestoreIndex{
		Project: p.project, Database: p.database, CollectionGroup: p.collGroup,
		SearchIndexOptions: jsonText(body["searchIndexOptions"]),
	}
	index.Multikey, _ = body["multikey"].(bool)
	index.Unique, _ = body["unique"].(bool)

	density := body[dbdriver.FirestoreFieldDensity]
	if density == "DENSITY_UNSPECIFIED" || density == float64(0) {
		density = nil
	}

	for _, f := range []struct {
		key string
		raw any
		dst *string
	}{
		{keyQueryScope, body[keyQueryScope], &index.QueryScope},
		{dbdriver.FirestoreFieldAPIScope, body[dbdriver.FirestoreFieldAPIScope], &index.APIScope},
		{dbdriver.FirestoreFieldDensity, density, &index.Density},
	} {
		if err := assignEnum(f.dst, f.raw, f.key); err != nil {
			return dbdriver.FirestoreIndex{}, err
		}
	}

	fields, err := parseIndexFields(body[segFields])
	if err != nil {
		return dbdriver.FirestoreIndex{}, err
	}

	index.Fields = fields

	return index, nil
}

// assignEnum reads an enum value into dst, leaving it for a null.
func assignEnum(dst *string, raw any, field string) error {
	if raw == nil {
		return nil
	}

	v, err := enumValue(raw, field)
	if err != nil {
		return err
	}

	*dst = v

	return nil
}

// jsonText is a decoded JSON value as text, "" for null.
func jsonText(v any) string {
	if v == nil {
		return ""
	}

	b, _ := json.Marshal(v) // v was decoded from JSON

	return string(b)
}

// parseIndexFields normalizes the fields array of an index create body.
func parseIndexFields(raw any) ([]dbdriver.FirestoreIndexField, error) {
	list, ok := raw.([]any)
	if !ok {
		return nil, nil
	}

	out := make([]dbdriver.FirestoreIndexField, 0, len(list))

	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, cerrors.New(cerrors.InvalidArgument, "invalid index field")
		}

		fr := dbdriver.FirestoreIndexField{FieldPath: stringField(m, "fieldPath")}

		if err := assignFieldMode(&fr, m); err != nil {
			return nil, err
		}

		out = append(out, fr)
	}

	return out, nil
}

// assignFieldMode sets the value modes of one index field. The driver allows one.
func assignFieldMode(fr *dbdriver.FirestoreIndexField, m map[string]any) error {
	fr.VectorConfig, fr.SearchConfig = jsonText(m["vectorConfig"]), jsonText(m["searchConfig"])

	if err := assignEnum(&fr.Order, m[dbdriver.FirestoreFieldOrder], dbdriver.FirestoreFieldOrder); err != nil {
		return err
	}

	return assignEnum(&fr.ArrayConfig, m[dbdriver.FirestoreFieldArrayConfig], dbdriver.FirestoreFieldArrayConfig)
}

// renderIndexFields builds the JSON array for an index's IndexField list,
// emitting order or arrayConfig only when set. Shared by the standalone Index
// resource and the field-embedded indexes in an IndexConfig.
func renderIndexFields(fields []dbdriver.FirestoreIndexField) []map[string]any {
	out := make([]map[string]any, 0, len(fields))

	for _, f := range fields {
		fm := map[string]any{"fieldPath": f.FieldPath}
		if f.Order != "" {
			fm[dbdriver.FirestoreFieldOrder] = f.Order
		}

		if f.ArrayConfig != "" {
			fm[dbdriver.FirestoreFieldArrayConfig] = f.ArrayConfig
		}

		out = append(out, fm)
	}

	return out
}

// renderIndex builds the JSON map for an Index resource.
func renderIndex(index *dbdriver.FirestoreIndex) map[string]any {
	return map[string]any{
		keyName:                         index.Name(),
		keyQueryScope:                   index.QueryScope,
		dbdriver.FirestoreFieldAPIScope: index.APIScope,
		segFields:                       renderIndexFields(index.Fields),
		keyState:                        indexStateReady,
	}
}
