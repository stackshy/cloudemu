package firestore

import (
	"context"
	"encoding/json"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

func fieldName(g driver.DocumentCollectionGroup, path string) string {
	return collectionGroupPrefix(g) + "/fields/" + path
}

// GetDocumentField returns the settings of a field. Only a configured field is
// stored; real Firestore reports any other one as inheriting its settings.
func (m *Mock) GetDocumentField(
	_ context.Context, group driver.DocumentCollectionGroup, path string,
) (*driver.DocumentField, error) {
	rec := m.storedField(group, path)

	return copyField(&rec), nil
}

func (m *Mock) storedField(group driver.DocumentCollectionGroup, path string) driver.DocumentField {
	if rec, ok := m.fieldRecords.Get(fieldName(group, path)); ok {
		return rec
	}

	return driver.DocumentField{Group: group, Path: path}
}

// ListDocumentFields returns the configured fields of a collection group,
// sorted by name.
func (m *Mock) ListDocumentFields(
	_ context.Context, group driver.DocumentCollectionGroup,
) ([]driver.DocumentField, error) {
	var out []driver.DocumentField

	records := m.fieldRecords.SortedValues()
	for i := range records {
		if inGroup(records[i].Group, group) {
			out = append(out, *copyField(&records[i]))
		}
	}

	return out, nil
}

// UpdateDocumentField applies the settings of config that mask selects, or
// every one present when mask is empty. Clearing indexConfig reverts the field
// to the settings it inherits.
func (m *Mock) UpdateDocumentField(
	_ context.Context, group driver.DocumentCollectionGroup, path string, mask []string, config map[string]any,
) (*driver.DocumentField, error) {
	paths, err := parseUpdateMask(mask, fieldMaskFields, fieldMaskReadOnly, fieldMaskSupported)
	if err != nil {
		return nil, err
	}

	m.mu.Lock() // one update at a time, so none is lost
	defer m.mu.Unlock()

	current := m.storedField(group, path)

	next, err := changeField(&current, config, paths)
	if err != nil {
		return nil, err
	}

	m.fieldRecords.Set(fieldName(group, path), next)

	return copyField(&next), nil
}

func copyField(rec *driver.DocumentField) *driver.DocumentField {
	out := *rec
	out.Indexes = slices.Clone(rec.Indexes)

	for i := range out.Indexes {
		out.Indexes[i].Fields = slices.Clone(out.Indexes[i].Fields)
	}

	return &out
}

// changeField applies indexConfig and ttlConfig from config (guided by mask,
// or all present fields when mask is nil) to a copy of cur and returns it.
func changeField(cur *driver.DocumentField, config map[string]any, mask map[string]bool) (driver.DocumentField, error) {
	indexConfig, err := fieldConfigObject(config, jsonIndexConfig, "IndexConfig")
	if err != nil {
		return driver.DocumentField{}, err
	}

	ttlConfig, err := fieldConfigObject(config, jsonTTLConfig, "TtlConfig")
	if err != nil {
		return driver.DocumentField{}, err
	}

	next := *cur

	if maskWants(mask, jsonIndexConfig, config) {
		// A cleared indexConfig reverts to the ancestor (default) config.
		next.HasIndexConfig = indexConfig != nil

		if next.Indexes, err = parseFieldIndexes(indexConfig["indexes"]); err != nil {
			return driver.DocumentField{}, err
		}
	}

	if maskWants(mask, jsonTTLConfig, config) {
		next.TTLEnabled = ttlConfig != nil
	}

	return next, nil
}

// fieldConfigObject returns the message-typed Field property key of config, or
// nil when it is absent or null. Proto3 JSON maps a message to an object, so
// any other value fails with InvalidArgument, whether or not a mask names it.
func fieldConfigObject(config map[string]any, key, message string) (map[string]any, error) {
	raw := config[key]
	if raw == nil {
		return nil, nil
	}

	cfg, ok := raw.(map[string]any)
	if !ok {
		shown, _ := json.Marshal(raw) // cannot fail: raw was decoded from JSON

		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value at 'field.%s' (google.firestore.admin.v1.Field.%s), %s", key, message, shown)
	}

	return cfg, nil
}

// parseFieldIndexes normalizes the indexes array of a field's IndexConfig. Each
// entry is an Index with its own queryScope and ordered/array fields.
func parseFieldIndexes(raw any) ([]driver.DocumentFieldIndex, error) {
	list, ok := raw.([]any)
	if !ok {
		return nil, nil
	}

	out := make([]driver.DocumentFieldIndex, 0, len(list))

	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, cerrors.New(cerrors.InvalidArgument, "invalid index config index")
		}

		fi := driver.DocumentFieldIndex{QueryScope: queryScopeCollection}

		if rawScope, present := m["queryScope"]; present {
			v, err := enumValue(rawScope, queryScopeByInt, "queryScope")
			if err != nil {
				return nil, err
			}

			fi.QueryScope = v
		}

		fields, err := parseIndexFields(m["fields"])
		if err != nil {
			return nil, err
		}

		fi.Fields = fields
		out = append(out, fi)
	}

	return out, nil
}

// maskWants reports whether an update should apply key: true when the field is in
// the mask, or (absent a mask) when it is present in the config.
func maskWants(mask map[string]bool, key string, config map[string]any) bool {
	if mask != nil {
		return mask[key]
	}

	_, present := config[key]

	return present
}
