package firestore

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// Index enum canonical names.
const (
	queryScopeCollection      = "COLLECTION"
	queryScopeCollectionGroup = "COLLECTION_GROUP"

	apiScopeAny = "ANY_API"

	orderAscending  = "ASCENDING"
	orderDescending = "DESCENDING"

	arrayConfigContains = "CONTAINS"

	indexStateReady = "READY"
)

//nolint:gochecknoglobals // static enum lookup tables (int→name) for index request normalization.
var (
	queryScopeByInt = map[int32]string{
		1: queryScopeCollection, 2: queryScopeCollectionGroup, 3: "COLLECTION_RECURSIVE",
	}

	apiScopeByInt = map[int32]string{0: apiScopeAny, 1: "DATASTORE_MODE_API", 2: "MONGODB_COMPATIBLE_API"}

	orderByInt = map[int32]string{1: orderAscending, 2: orderDescending}

	arrayConfigByInt = map[int32]string{1: arrayConfigContains}
)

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
	writeList(w, "indexes", indexes, err, renderIndex)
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

// indexOf is the index a create body asks for.
func indexOf(p *adminPath, body map[string]any) (dbdriver.FirestoreIndex, error) {
	index := dbdriver.FirestoreIndex{
		Project: p.project, Database: p.database, CollectionGroup: p.collGroup,
		QueryScope: queryScopeCollection, APIScope: apiScopeAny,
	}

	if raw, present := body[keyQueryScope]; present {
		v, err := enumValue(raw, queryScopeByInt, keyQueryScope)
		if err != nil {
			return dbdriver.FirestoreIndex{}, err
		}

		index.QueryScope = v
	}

	if raw, present := body["apiScope"]; present {
		v, err := enumValue(raw, apiScopeByInt, "apiScope")
		if err != nil {
			return dbdriver.FirestoreIndex{}, err
		}

		index.APIScope = v
	}

	fields, err := parseIndexFields(body[segFields])
	if err != nil {
		return dbdriver.FirestoreIndex{}, err
	}

	index.Fields = fields

	return index, nil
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

// assignFieldMode sets the order or arrayConfig of one index field.
func assignFieldMode(fr *dbdriver.FirestoreIndexField, m map[string]any) error {
	if raw, present := m["order"]; present {
		v, err := enumValue(raw, orderByInt, "order")
		if err != nil {
			return err
		}

		fr.Order = v
	}

	if raw, present := m["arrayConfig"]; present {
		v, err := enumValue(raw, arrayConfigByInt, "arrayConfig")
		if err != nil {
			return err
		}

		fr.ArrayConfig = v
	}

	return nil
}

// renderIndexFields builds the JSON array for an index's IndexField list,
// emitting order or arrayConfig only when set. Shared by the standalone Index
// resource and the field-embedded indexes in an IndexConfig.
func renderIndexFields(fields []dbdriver.FirestoreIndexField) []map[string]any {
	out := make([]map[string]any, 0, len(fields))

	for _, f := range fields {
		fm := map[string]any{"fieldPath": f.FieldPath}
		if f.Order != "" {
			fm["order"] = f.Order
		}

		if f.ArrayConfig != "" {
			fm["arrayConfig"] = f.ArrayConfig
		}

		out = append(out, fm)
	}

	return out
}

// renderIndex builds the JSON map for an Index resource.
func renderIndex(index *dbdriver.FirestoreIndex) map[string]any {
	return map[string]any{
		keyName:       index.Name(),
		keyQueryScope: index.QueryScope,
		"apiScope":    index.APIScope,
		segFields:     renderIndexFields(index.Fields),
		keyState:      indexStateReady,
	}
}
