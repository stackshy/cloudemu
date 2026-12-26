package firestore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// Index enum canonical names.
const (
	queryScopeCollection      = "COLLECTION"
	queryScopeCollectionGroup = "COLLECTION_GROUP"

	apiScopeAny     = "ANY_API"
	apiScopeMongoDB = "MONGODB_COMPATIBLE_API"

	densitySparseAll = "SPARSE_ALL"

	orderAscending  = "ASCENDING"
	orderDescending = "DESCENDING"

	arrayConfigContains = "CONTAINS"
)

// Number of fields a composite index may have.
const (
	minIndexFields = 2
	maxIndexFields = 100
)

// indexIDBytes is how much of the definition's hash an index id carries.
const indexIDBytes = 8

// Value modes of an index field, a oneof in google.firestore.admin.v1.Index.
const (
	jsonOrder        = "order"
	jsonArrayConfig  = "arrayConfig"
	jsonVectorConfig = "vectorConfig"
	jsonSearchConfig = "searchConfig"
)

//nolint:gochecknoglobals // static enum lookup tables (int→name) for index request normalization.
var (
	queryScopeByInt = map[int32]string{
		1: queryScopeCollection, 2: queryScopeCollectionGroup, 3: "COLLECTION_RECURSIVE",
	}

	apiScopeByInt = map[int32]string{0: apiScopeAny, 1: "DATASTORE_MODE_API", 2: apiScopeMongoDB}

	densityByInt = map[int32]string{1: densitySparseAll, 2: "SPARSE_ANY", 3: "DENSE"}

	orderByInt = map[int32]string{1: orderAscending, 2: orderDescending}

	arrayConfigByInt = map[int32]string{1: arrayConfigContains}
)

// documentNameField is the field path of a document's name.
const documentNameField = "__name__"

// collectionGroupPrefix starts the resource names of the indexes and fields of
// a collection group.
func collectionGroupPrefix(g driver.DocumentCollectionGroup) string {
	return databaseName(g.Project, g.Database) + "/collectionGroups/" + g.ID
}

// inGroup reports whether a listing of want includes the resources of g.
func inGroup(g, want driver.DocumentCollectionGroup) bool {
	if want.ID == driver.AllCollectionGroups {
		want.ID = g.ID
	}

	return g == want
}

func indexName(g driver.DocumentCollectionGroup, id string) string {
	return collectionGroupPrefix(g) + "/indexes/" + id
}

// CreateDocumentIndex creates a composite index.
func (m *Mock) CreateDocumentIndex(
	_ context.Context, group driver.DocumentCollectionGroup, config map[string]any,
) (*driver.DocumentIndex, error) {
	rec, err := buildIndexRecord(group, config)
	if err != nil {
		return nil, err
	}

	name := indexName(group, rec.ID)

	// The id is derived from the definition, so claiming the name also refuses
	// a second index with the same definition.
	if !m.indexRecords.SetIfAbsent(name, rec) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "index already exists: %s", name)
	}

	return copyIndex(&rec), nil
}

// GetDocumentIndex returns a composite index.
func (m *Mock) GetDocumentIndex(
	_ context.Context, group driver.DocumentCollectionGroup, id string,
) (*driver.DocumentIndex, error) {
	rec, ok := m.indexRecords.Get(indexName(group, id))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "index %q not found", id)
	}

	return copyIndex(&rec), nil
}

// ListDocumentIndexes returns the composite indexes of a collection group,
// sorted by name.
func (m *Mock) ListDocumentIndexes(
	_ context.Context, group driver.DocumentCollectionGroup,
) ([]driver.DocumentIndex, error) {
	var out []driver.DocumentIndex

	records := m.indexRecords.SortedValues()
	for i := range records {
		if inGroup(records[i].Group, group) {
			out = append(out, *copyIndex(&records[i]))
		}
	}

	return out, nil
}

// DeleteDocumentIndex deletes a composite index.
func (m *Mock) DeleteDocumentIndex(_ context.Context, group driver.DocumentCollectionGroup, id string) error {
	if !m.indexRecords.Delete(indexName(group, id)) {
		return cerrors.Newf(cerrors.NotFound, "index %q not found", id)
	}

	return nil
}

func copyIndex(rec *driver.DocumentIndex) *driver.DocumentIndex {
	out := *rec
	out.Fields = slices.Clone(rec.Fields)

	return &out
}

// buildIndexRecord constructs an index record from its config.
func buildIndexRecord(group driver.DocumentCollectionGroup, config map[string]any) (driver.DocumentIndex, error) {
	rec := driver.DocumentIndex{
		Group:      group,
		QueryScope: queryScopeCollection,
		APIScope:   apiScopeAny,
	}

	if raw, present := config["queryScope"]; present {
		v, err := enumValue(raw, queryScopeByInt, "queryScope")
		if err != nil {
			return driver.DocumentIndex{}, err
		}

		rec.QueryScope = v
	}

	if raw, present := config["apiScope"]; present {
		v, err := enumValue(raw, apiScopeByInt, "apiScope")
		if err != nil {
			return driver.DocumentIndex{}, err
		}

		rec.APIScope = v
	}

	fields, err := parseIndexFields(config["fields"])
	if err != nil {
		return driver.DocumentIndex{}, err
	}

	rec.Fields = fields

	density, err := indexDensity(config)
	if err != nil {
		return driver.DocumentIndex{}, err
	}

	// Only Enterprise edition databases have the MongoDB compatible API and a
	// density other than SPARSE_ALL.
	enterprise := rec.APIScope == apiScopeMongoDB || density != densitySparseAll

	err = validateIndexFields(&rec, enterprise)
	if err != nil {
		return driver.DocumentIndex{}, err
	}

	rec.ID, err = indexIDOf(&rec, config, density, enterprise)

	return rec, err
}

// indexDensity returns the density of an index config. SPARSE_ALL is the
// default of a Standard edition database. A JSON null is an unset field.
func indexDensity(config map[string]any) (string, error) {
	raw := config["density"]
	if raw == nil || raw == "DENSITY_UNSPECIFIED" || raw == float64(0) {
		return densitySparseAll, nil
	}

	return enumValue(raw, densityByInt, "density")
}

// validateIndexFields checks the number of fields of a composite index and
// that each names a path. One field is enough where automatic single-field
// indexes do not cover it: in Enterprise edition databases, for __name__, and
// for a vector or search config (a field with neither order nor arrayConfig).
func validateIndexFields(rec *driver.DocumentIndex, enterprise bool) error {
	for i, f := range rec.Fields {
		if f.FieldPath == "" {
			return cerrors.Newf(cerrors.InvalidArgument, "index.fields[%d].fieldPath must not be empty", i)
		}
	}

	n := len(rec.Fields)

	if n == 1 {
		f := rec.Fields[0]
		if enterprise || f.FieldPath == documentNameField || (f.Order == "" && f.ArrayConfig == "") {
			return nil
		}

		return cerrors.Newf(cerrors.InvalidArgument,
			"this index is not necessary, configure field %q using single field index controls", f.FieldPath)
	}

	if n < minIndexFields || n > maxIndexFields {
		return cerrors.Newf(cerrors.InvalidArgument,
			"index.fields must have %d to %d fields, got %d", minIndexFields, maxIndexFields, n)
	}

	return nil
}

// indexIDOf derives the index id from the definition: what the record holds
// plus the settings of config that the record does not model.
func indexIDOf(rec *driver.DocumentIndex, config map[string]any, density string, enterprise bool) (string, error) {
	modes := make([][]any, 0, len(rec.Fields))
	named := false

	list, _ := config["fields"].([]any)
	for i, f := range rec.Fields {
		m, _ := list[i].(map[string]any)
		modes = append(modes, []any{f.FieldPath, f.Order, f.ArrayConfig, m[jsonVectorConfig], m[jsonSearchConfig]})
		named = named || f.FieldPath == documentNameField
	}

	// Standard edition adds __name__ as the last field, in the direction of
	// the field before it, or ascending after a field that has none.
	if !named && !enterprise {
		order := rec.Fields[len(rec.Fields)-1].Order
		if order == "" {
			order = orderAscending
		}

		modes = append(modes, []any{documentNameField, order, "", nil, nil})
	}

	definition, err := json.Marshal([]any{
		rec.QueryScope, rec.APIScope, density, boolSetting(config, "multikey"), boolSetting(config, "unique"),
		config["searchIndexOptions"], modes,
	})
	if err != nil {
		return "", err
	}

	sum := sha256.Sum256(definition)

	return "index-" + hex.EncodeToString(sum[:indexIDBytes]), nil
}

// boolSetting returns config[key] with an explicit false as nil: for a proto3 bool,
// absent, null and false are the same value.
func boolSetting(config map[string]any, key string) any {
	if v, ok := config[key].(bool); ok && !v {
		return nil
	}

	return config[key]
}

// parseIndexFields normalizes the fields array of an index config.
func parseIndexFields(raw any) ([]driver.DocumentIndexField, error) {
	list, ok := raw.([]any)
	if !ok {
		return nil, nil
	}

	out := make([]driver.DocumentIndexField, 0, len(list))

	for i, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, cerrors.New(cerrors.InvalidArgument, "invalid index field")
		}

		fr := driver.DocumentIndexField{FieldPath: stringField(m, "fieldPath")}

		if err := assignFieldMode(&fr, m, i); err != nil {
			return nil, err
		}

		out = append(out, fr)
	}

	return out, nil
}

// assignFieldMode sets the order or arrayConfig of index field i, which may
// carry one value mode only.
func assignFieldMode(fr *driver.DocumentIndexField, m map[string]any, i int) error {
	set := ""

	for _, mode := range []string{jsonOrder, jsonArrayConfig, jsonVectorConfig, jsonSearchConfig} {
		if m[mode] == nil {
			continue
		}

		if set != "" {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value at 'index.fields[%d]' (oneof), oneof field 'value_mode' is already set to '%s'. Cannot set '%s'",
				i, set, mode)
		}

		set = mode
	}

	if raw, present := m[jsonOrder]; present {
		v, err := enumValue(raw, orderByInt, jsonOrder)
		if err != nil {
			return err
		}

		fr.Order = v
	}

	if raw, present := m[jsonArrayConfig]; present {
		v, err := enumValue(raw, arrayConfigByInt, jsonArrayConfig)
		if err != nil {
			return err
		}

		fr.ArrayConfig = v
	}

	return nil
}
