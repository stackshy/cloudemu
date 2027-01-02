package bigquery

import (
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/bigquery/driver"
)

// Field modes and the canonical type names canonicalFieldType returns.
const (
	modeNullable = "NULLABLE"
	modeRequired = "REQUIRED"
	modeRepeated = "REPEATED"

	typeInt64   = "INT64"
	typeFloat64 = "FLOAT64"
	typeBool    = "BOOL"
	typeStruct  = "STRUCT"
)

// validFieldMode reports whether mode is a mode a schema field may carry.
// An empty mode means NULLABLE (see defaultModes), so fieldMode is applied
// before this check.
func validFieldMode(mode string) bool {
	switch mode {
	case modeNullable, modeRequired, modeRepeated:
		return true
	default:
		return false
	}
}

// canonicalFieldType maps a BigQuery field type to its canonical name, so the
// legacy and standard spellings of one type compare equal. The second result
// is false for a type BigQuery does not have. FOREIGN names a column of an
// external table.
// https://cloud.google.com/bigquery/docs/reference/standard-sql/data-types
func canonicalFieldType(fieldType string) (string, bool) {
	switch strings.ToUpper(fieldType) {
	case "STRING", "BYTES", "NUMERIC", "BIGNUMERIC", "TIMESTAMP", "DATE",
		"TIME", "DATETIME", "GEOGRAPHY", "JSON", "INTERVAL", "RANGE", "FOREIGN":
		return strings.ToUpper(fieldType), true
	case "INTEGER", typeInt64:
		return typeInt64, true
	case "FLOAT", typeFloat64:
		return typeFloat64, true
	case "BOOLEAN", typeBool:
		return typeBool, true
	case "RECORD", typeStruct:
		return typeStruct, true
	default:
		return "", false
	}
}

// fieldMode returns the effective mode of a field: NULLABLE when none is set.
func fieldMode(f *driver.Field) string {
	if f.Mode == "" {
		return modeNullable
	}

	return strings.ToUpper(f.Mode)
}

// validateSchema checks a schema BigQuery would accept on its own: every
// field names a real type and a real mode, sibling names are unique, and
// only a RECORD/STRUCT field carries nested fields.
func validateSchema(fields []driver.Field) error {
	seen := make(map[string]bool, len(fields))

	for i := range fields {
		if err := validateField(&fields[i], seen); err != nil {
			return err
		}
	}

	return nil
}

// validateField checks one field and, for a RECORD/STRUCT, its nested fields.
func validateField(f *driver.Field, seen map[string]bool) error {
	if f.Name == "" {
		return cerrors.New(cerrors.InvalidArgument, "schema field name is required")
	}

	if seen[strings.ToLower(f.Name)] {
		return cerrors.Newf(cerrors.InvalidArgument, "duplicate field name %q in schema", f.Name)
	}

	seen[strings.ToLower(f.Name)] = true

	canonical, ok := canonicalFieldType(f.Type)
	if !ok {
		return cerrors.Newf(cerrors.InvalidArgument, "field %q has invalid type %q", f.Name, f.Type)
	}

	if !validFieldMode(fieldMode(f)) {
		return cerrors.Newf(cerrors.InvalidArgument, "field %q has invalid mode %q", f.Name, f.Mode)
	}

	if len(f.Fields) > 0 && canonical != typeStruct {
		return cerrors.Newf(cerrors.InvalidArgument,
			"field %q of type %s must not have nested fields", f.Name, f.Type)
	}

	return validateSchema(f.Fields)
}

// validateSchemaChange checks a schema replacing an existing table's schema
// against the changes BigQuery allows through tables.patch / tables.update:
// a column may be added only as NULLABLE or REPEATED, an existing column
// keeps its type, its mode may only relax from REQUIRED to NULLABLE, and a
// column may not be dropped. Adding a NULLABLE column and relaxing REQUIRED
// to NULLABLE stay allowed. A table with no schema yet has no existing
// columns to protect, so its first schema may carry REQUIRED columns, as at
// creation time. The refusal messages use BigQuery's own words.
// https://cloud.google.com/bigquery/docs/managing-table-schemas
// https://cloud.google.com/bigquery/docs/troubleshooting-errors
func validateSchemaChange(existing, updated []driver.Field) error {
	if err := validateSchema(updated); err != nil {
		return err
	}

	if len(existing) == 0 {
		return nil
	}

	return checkSchemaChange(existing, updated)
}

// checkSchemaChange is validateSchemaChange for one level of fields, recursing
// into the nested fields of a RECORD/STRUCT that exists on both sides.
func checkSchemaChange(existing, updated []driver.Field) error {
	byName := make(map[string]*driver.Field, len(updated))
	for i := range updated {
		byName[strings.ToLower(updated[i].Name)] = &updated[i]
	}

	for i := range existing {
		old := &existing[i]

		next, ok := byName[strings.ToLower(old.Name)]
		if !ok {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Field %s is missing in new schema", old.Name)
		}

		if err := checkFieldChange(old, next); err != nil {
			return err
		}
	}

	existingNames := make(map[string]bool, len(existing))
	for i := range existing {
		existingNames[strings.ToLower(existing[i].Name)] = true
	}

	for i := range updated {
		f := &updated[i]
		if !existingNames[strings.ToLower(f.Name)] && fieldMode(f) == modeRequired {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Cannot add required fields to an existing schema. (field: %s)", f.Name)
		}
	}

	return nil
}

// checkFieldChange checks one existing field against its updated form.
func checkFieldChange(old, next *driver.Field) error {
	oldType, _ := canonicalFieldType(old.Type)
	nextType, _ := canonicalFieldType(next.Type)

	if oldType != nextType {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Field %s has changed type from %s to %s", old.Name, old.Type, next.Type)
	}

	oldMode, nextMode := fieldMode(old), fieldMode(next)
	if oldMode != nextMode && !(oldMode == modeRequired && nextMode == modeNullable) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Field %s has changed mode from %s to %s", old.Name, oldMode, nextMode)
	}

	if oldType == typeStruct {
		return checkSchemaChange(old.Fields, next.Fields)
	}

	return nil
}
