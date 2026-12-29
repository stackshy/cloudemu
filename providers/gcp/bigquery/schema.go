package bigquery

import (
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/bigquery/driver"
)

// fieldModes are the modes a schema field may carry. An empty mode means
// NULLABLE (see defaultModes).
var fieldModes = map[string]bool{
	"NULLABLE": true,
	"REQUIRED": true,
	"REPEATED": true,
}

// canonicalFieldType maps a BigQuery field type to its canonical name, so the
// legacy and standard spellings of one type compare equal. The second result
// is false for a type BigQuery does not have.
// https://cloud.google.com/bigquery/docs/reference/standard-sql/data-types
func canonicalFieldType(fieldType string) (string, bool) {
	switch strings.ToUpper(fieldType) {
	case "STRING", "BYTES", "NUMERIC", "BIGNUMERIC", "TIMESTAMP", "DATE",
		"TIME", "DATETIME", "GEOGRAPHY", "JSON", "INTERVAL", "RANGE":
		return strings.ToUpper(fieldType), true
	case "INTEGER", "INT64":
		return "INT64", true
	case "FLOAT", "FLOAT64":
		return "FLOAT64", true
	case "BOOLEAN", "BOOL":
		return "BOOL", true
	case "RECORD", "STRUCT":
		return "STRUCT", true
	default:
		return "", false
	}
}

// fieldMode returns the effective mode of a field: NULLABLE when none is set.
func fieldMode(f driver.Field) string {
	if f.Mode == "" {
		return "NULLABLE"
	}

	return strings.ToUpper(f.Mode)
}

// validateSchema checks a schema BigQuery would accept on its own: every
// field names a real type and a real mode, sibling names are unique, and
// only a RECORD/STRUCT field carries nested fields.
func validateSchema(fields []driver.Field) error {
	seen := make(map[string]bool, len(fields))

	for _, f := range fields {
		if err := validateField(f, seen); err != nil {
			return err
		}
	}

	return nil
}

// validateField checks one field and, for a RECORD/STRUCT, its nested fields.
func validateField(f driver.Field, seen map[string]bool) error {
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

	if !fieldModes[fieldMode(f)] {
		return cerrors.Newf(cerrors.InvalidArgument, "field %q has invalid mode %q", f.Name, f.Mode)
	}

	if len(f.Fields) > 0 && canonical != "STRUCT" {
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
// to NULLABLE stay allowed.
// https://cloud.google.com/bigquery/docs/managing-table-schemas
func validateSchemaChange(existing, updated []driver.Field) error {
	if err := validateSchema(updated); err != nil {
		return err
	}

	return checkSchemaChange(existing, updated)
}

// checkSchemaChange is validateSchemaChange for one level of fields, recursing
// into the nested fields of a RECORD/STRUCT that exists on both sides.
func checkSchemaChange(existing, updated []driver.Field) error {
	byName := make(map[string]driver.Field, len(updated))
	for _, f := range updated {
		byName[strings.ToLower(f.Name)] = f
	}

	for _, old := range existing {
		next, ok := byName[strings.ToLower(old.Name)]
		if !ok {
			return cerrors.Newf(cerrors.InvalidArgument,
				"cannot delete field %q from an existing schema", old.Name)
		}

		if err := checkFieldChange(old, next); err != nil {
			return err
		}
	}

	existingNames := make(map[string]bool, len(existing))
	for _, f := range existing {
		existingNames[strings.ToLower(f.Name)] = true
	}

	for _, f := range updated {
		if !existingNames[strings.ToLower(f.Name)] && fieldMode(f) == "REQUIRED" {
			return cerrors.New(cerrors.InvalidArgument,
				"cannot add required fields to an existing schema")
		}
	}

	return nil
}

// checkFieldChange checks one existing field against its updated form.
func checkFieldChange(old, next driver.Field) error {
	oldType, _ := canonicalFieldType(old.Type)
	nextType, _ := canonicalFieldType(next.Type)

	if oldType != nextType {
		return cerrors.Newf(cerrors.InvalidArgument,
			"cannot change the type of field %q from %s to %s", old.Name, old.Type, next.Type)
	}

	oldMode, nextMode := fieldMode(old), fieldMode(next)
	if oldMode != nextMode && !(oldMode == "REQUIRED" && nextMode == "NULLABLE") {
		return cerrors.Newf(cerrors.InvalidArgument,
			"cannot change the mode of field %q from %s to %s", old.Name, oldMode, nextMode)
	}

	if oldType == "STRUCT" {
		return checkSchemaChange(old.Fields, next.Fields)
	}

	return nil
}
