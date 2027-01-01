package firestore

import (
	"cmp"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// Database ID rules from google.firestore.admin.v1.CreateDatabaseRequest.
var (
	databaseIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{2,61}[a-z0-9]$`)
	uuidLikeID        = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// validateDatabaseID accepts "(default)" or 4-63 lowercase letters, digits and
// hyphens that start with a letter, end with a letter or digit and do not look
// like a UUID.
func validateDatabaseID(id string) error {
	switch {
	case id == driver.FirestoreDefaultDatabase:
		return nil
	case !databaseIDPattern.MatchString(id):
		return cerrors.Newf(cerrors.InvalidArgument,
			"databaseId %q must be %q or 4-63 lowercase letters, digits, or hyphens, "+
				"starting with a letter and ending with a letter or digit", id, driver.FirestoreDefaultDatabase)
	case uuidLikeID.MatchString(id):
		return cerrors.Newf(cerrors.InvalidArgument, "databaseId %q must not be UUID-like", id)
	}

	return nil
}

// fieldName names of the Database properties an update mask may hold.
const (
	maskName = "name"
	maskEtag = "etag"
	maskTags = "tags"

	maskIndexConfig = "indexConfig"
	maskTTLConfig   = "ttlConfig"

	maskOutputOnly = "output-only"
	maskImmutable  = "immutable"
)

//nolint:gochecknoglobals // static updateMask tables
var (
	databaseMaskFields = []string{
		maskName, driver.FirestoreFieldType, driver.FirestoreFieldConcurrency, driver.FirestoreFieldAppEngine,
		driver.FirestoreFieldPITR, driver.FirestoreFieldDeleteProtection, driver.FirestoreFieldRealtimeUpdates,
		driver.FirestoreFieldDataAccess, driver.FirestoreFieldMongodbAccess, maskEtag,
	}

	// cmekConfig is fixed at creation: "You can't enable CMEK on existing
	// databases" (https://cloud.google.com/firestore/native/docs/cmek).
	databaseMaskFixed = map[string]string{
		"locationId": maskImmutable, "databaseEdition": maskImmutable, maskTags: maskImmutable, "cmekConfig": maskImmutable,
		"uid": maskOutputOnly, "createTime": maskOutputOnly, "updateTime": maskOutputOnly, "deleteTime": maskOutputOnly,
		"versionRetentionPeriod": maskOutputOnly, "earliestVersionTime": maskOutputOnly, "keyPrefix": maskOutputOnly,
		"previousId": maskOutputOnly, "sourceInfo": maskOutputOnly, "freeTier": maskOutputOnly,
	}

	fieldMaskFields = []string{maskIndexConfig, maskTTLConfig}
	fieldMaskFixed  = map[string]string{maskName: "resource name cannot be changed"}
)

// checkMask refuses a mask path that names nothing an update can change. A
// nested path is as fixed as the field that holds it.
func checkMask(paths, allowed []string, fixed map[string]string) error {
	for _, path := range paths {
		if slices.Contains(allowed, path) {
			continue
		}

		root, _, _ := strings.Cut(path, ".")
		if reason, ok := fixed[root]; ok {
			return cerrors.Newf(cerrors.InvalidArgument, "cannot update field %q: %s; supported paths: %s",
				path, reason, strings.Join(allowed, ", "))
		}

		return cerrors.Newf(cerrors.InvalidArgument, "invalid updateMask path %q; supported paths: %s",
			path, strings.Join(allowed, ", "))
	}

	return nil
}

// hasDocuments reports whether a database holds a document. Caller must hold
// m.mu.
func (m *Mock) hasDocuments(project, database string) bool {
	prefix := firestorevalue.NamespacePrefix(project, database)

	for table, cd := range m.collections {
		if strings.HasPrefix(table, prefix) && len(cd.items.All()) > 0 {
			return true
		}
	}

	return false
}

// Number of fields a composite index may have.
const (
	minIndexFields = 2
	maxIndexFields = 100
)

// checkValueMode refuses an index field with more than one value mode, a oneof
// in google.firestore.admin.v1.Index.
func checkValueMode(i int, f *driver.FirestoreIndexField) error {
	set := ""

	for _, mode := range []struct{ name, value string }{
		{driver.FirestoreFieldOrder, f.Order}, {driver.FirestoreFieldArrayConfig, f.ArrayConfig},
		{"vectorConfig", f.VectorConfig}, {"searchConfig", f.SearchConfig},
	} {
		if mode.value == "" {
			continue
		}

		if set != "" {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value at 'index.fields[%d]' (oneof), oneof field 'value_mode' is already set to '%s'. Cannot set '%s'",
				i, set, mode.name)
		}

		set = mode.name
	}

	return nil
}

// density is the density of index. One saved without it has the default.
func density(index *driver.FirestoreIndex) string {
	return cmp.Or(index.Density, driver.FirestoreDensitySparseAll)
}

// canonicalJSON writes a JSON value with sorted keys and no spaces, so that two
// spellings of one config compare as equal. Anything else stays as it is.
func canonicalJSON(s string) string {
	var v any
	if json.Unmarshal([]byte(s), &v) != nil {
		return s
	}

	b, _ := json.Marshal(v) // a decoded value always encodes

	return string(b)
}

// vectorConfigKey is canonicalJSON for a vector config. ProtoJSON reads its
// int32 dimension from 3, "3" or 3.0 alike, and reads 0 or null as unset.
func vectorConfigKey(s string) string {
	var v map[string]any
	if json.Unmarshal([]byte(s), &v) != nil {
		return s
	}

	switch d := v["dimension"].(type) {
	case string:
		if n, err := strconv.ParseFloat(d, 64); err == nil {
			v["dimension"] = n
		}
	case nil:
		delete(v, "dimension")
	}

	if v["dimension"] == float64(0) {
		delete(v, "dimension")
	}

	b, _ := json.Marshal(v) // a decoded value or a parsed number

	return string(b)
}

// enterprise reports whether only an Enterprise edition database has index: one
// of the MongoDB compatible API, or with a density other than SPARSE_ALL.
func enterprise(index *driver.FirestoreIndex) bool {
	return index.APIScope == driver.FirestoreAPIScopeMongoDB || density(index) != driver.FirestoreDensitySparseAll
}

// checkCompositeFields checks the number of fields of a composite index and that
// each names a path. One field is enough where automatic single-field indexes do
// not cover it: in Enterprise edition databases, for __name__, and for a vector
// or search config.
func checkCompositeFields(index *driver.FirestoreIndex) error {
	for i, f := range index.Fields {
		if f.FieldPath == "" {
			return cerrors.Newf(cerrors.InvalidArgument, "index.fields[%d].fieldPath must not be empty", i)
		}
	}

	n := len(index.Fields)
	if n == 1 {
		f := index.Fields[0]
		if enterprise(index) || f.FieldPath == fieldName || (f.Order == "" && f.ArrayConfig == "") {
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

// indexDefinition is what makes two indexes of a collection group the same one.
// Standard edition adds __name__ as the last field, in the direction of the
// field before it, or ascending after a field that has none.
func indexDefinition(index *driver.FirestoreIndex) string {
	fields := slices.Clone(index.Fields)
	for i := range fields {
		fields[i].VectorConfig = vectorConfigKey(fields[i].VectorConfig)
		fields[i].SearchConfig = canonicalJSON(fields[i].SearchConfig)
	}

	named := slices.ContainsFunc(fields, func(f driver.FirestoreIndexField) bool { return f.FieldPath == fieldName })

	if !named && !enterprise(index) && len(fields) > 0 {
		order := fields[len(fields)-1].Order
		if order == "" {
			order = "ASCENDING"
		}

		fields = append(fields, driver.FirestoreIndexField{FieldPath: fieldName, Order: order})
	}

	b, _ := json.Marshal([]any{ // strings and bools always encode
		index.QueryScope, index.APIScope, density(index), index.Multikey, index.Unique,
		canonicalJSON(index.SearchIndexOptions), fields,
	})

	return string(b)
}
