package bigquery

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/bigquery/driver"
)

// tableTypeTable / tableTypeView are the table.type enum values the control
// plane assigns: a base TABLE, or a logical VIEW when the request carries a
// view definition.
const (
	tableTypeTable = "TABLE"
	tableTypeView  = "VIEW"
)

// InsertTable creates a table under project/datasetID.
func (m *Mock) InsertTable(_ context.Context, project, datasetID string, tbl *driver.Table) (*driver.Table, error) {
	if tbl == nil || tbl.TableID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "tableReference.tableId is required")
	}

	entry, ok := m.datasets.Get(dsKey(project, datasetID))
	if !ok {
		return nil, notFoundDataset(project, datasetID)
	}

	if err := validateSchema(tbl.Schema); err != nil {
		return nil, err
	}

	now := m.now()
	stored := tbl.Clone()
	stored.ProjectID = project
	stored.DatasetID = datasetID
	defaultModes(stored.Schema)
	stored.Type = tableType(tbl)
	stored.Etag = newEtag()
	stored.CreationTime = now
	stored.LastModifiedTime = now

	if !entry.tables.SetIfAbsent(tbl.TableID, stored) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "table %s:%s.%s already exists", project, datasetID, tbl.TableID)
	}

	return stored.Clone(), nil
}

// defaultModes sets the mode of every field that names none, nested ones
// included.
// https://cloud.google.com/bigquery/docs/reference/rest/v2/tables#TableFieldSchema
func defaultModes(fields []driver.Field) {
	for i := range fields {
		fields[i].Mode = cmp.Or(fields[i].Mode, "NULLABLE")
		defaultModes(fields[i].Fields)
	}
}

// checkAppendedFields rejects new columns inserted before existing
// ones; BigQuery only allows appending columns at the end.
func validateFieldChange(oldByName map[string]driver.Field, newField *driver.Field) error {
	oldField, ok := oldByName[strings.ToLower(newField.Name)]
	if !ok {
		if canonicalFieldMode(newField.Mode) == fieldModeRequired {
			return cerrors.Newf(cerrors.InvalidArgument, "adding a REQUIRED column %q is not allowed", newField.Name)
		}

		return nil
	}

	if canonicalFieldType(oldField.Type) != canonicalFieldType(newField.Type) {
		return cerrors.Newf(cerrors.InvalidArgument, "changing the type of column %q is not allowed", newField.Name)
	}

	if err := validateModeAndNested(&oldField, newField); err != nil {
		return err
	}

	return nil
}

func checkAppendedFields(oldByName map[string]driver.Field, newSchema []driver.Field) error {
	seenNewField := false

	for _, f := range newSchema {
		_, ok := oldByName[strings.ToLower(f.Name)]
		if ok && seenNewField {
			return cerrors.Newf(cerrors.InvalidArgument, "adding a column in the middle of the schema is not allowed; append new columns at the end")
		}

		if !ok {
			seenNewField = true
		}
	}

	return nil
}

func checkRemovedFields(oldSchema []driver.Field, newByName map[string]driver.Field) error {
	for _, oldField := range oldSchema {
		if _, ok := newByName[strings.ToLower(oldField.Name)]; !ok {
			return cerrors.Newf(cerrors.InvalidArgument, "removing column %q is not allowed", oldField.Name)
		}
	}

	return nil
}

func validateModeAndNested(oldField, newField *driver.Field) error {
	oldMode := canonicalFieldMode(oldField.Mode)
	newMode := canonicalFieldMode(newField.Mode)

	if oldMode != newMode && !(oldMode == fieldModeRequired && newMode == fieldModeNullable) {
		return cerrors.Newf(
			cerrors.InvalidArgument,
			"changing the mode of column %q from %q to %q is not allowed",
			newField.Name, oldMode, newMode,
		)
	}

	if len(oldField.Fields) > 0 || len(newField.Fields) > 0 {
		return validateSchemaChange(oldField.Fields, newField.Fields)
	}

	return nil
}

// GetTable returns the table, or NotFound.
func (m *Mock) GetTable(_ context.Context, project, datasetID, tableID string) (*driver.Table, error) {
	entry, ok := m.datasets.Get(dsKey(project, datasetID))
	if !ok {
		return nil, notFoundDataset(project, datasetID)
	}

	tbl, ok := entry.tables.Get(tableID)
	if !ok {
		return nil, notFoundTable(project, datasetID, tableID)
	}

	return tbl.Clone(), nil
}

// ListTables returns every table in the dataset ordered by tableId.
func (m *Mock) ListTables(_ context.Context, project, datasetID string) ([]*driver.Table, error) {
	entry, ok := m.datasets.Get(dsKey(project, datasetID))
	if !ok {
		return nil, notFoundDataset(project, datasetID)
	}

	tables := entry.tables.SortedValues()
	out := make([]*driver.Table, 0, len(tables))

	for _, tbl := range tables {
		out = append(out, tbl.Clone())
	}

	return out, nil
}

// PatchTable merges the supplied fields into the table.
func (m *Mock) PatchTable(
	_ context.Context, project, datasetID, tableID string, patch *driver.TablePatch,
) (*driver.Table, error) {
	return m.applyTable(project, datasetID, tableID, patch, false)
}

// UpdateTable replaces the table's mutable fields.
func (m *Mock) UpdateTable(
	_ context.Context, project, datasetID, tableID string, patch *driver.TablePatch,
) (*driver.Table, error) {
	return m.applyTable(project, datasetID, tableID, patch, true)
}

// applyTable applies a patch (merge) or update (replace) to a table.
func (m *Mock) applyTable(
	project, datasetID, tableID string, patch *driver.TablePatch, replace bool,
) (*driver.Table, error) {
	if patch == nil {
		patch = &driver.TablePatch{}
	}

	entry, ok := m.datasets.Get(dsKey(project, datasetID))
	if !ok {
		return nil, notFoundDataset(project, datasetID)
	}

	var out *driver.Table

	found, err := entry.tables.Mutate(tableID, func(p **driver.Table) error {
		tbl := *p
		if err := checkEtag(patch.Etag, tbl.Etag); err != nil {
			return err
		}

		if patch.SchemaSet {
			if err := validateSchemaChange(tbl.Schema, patch.Schema); err != nil {
				return err
			}
		}

		applyTableFields(tbl, patch, replace)
		tbl.Type = tableType(tbl)
		tbl.Etag = newEtag()
		tbl.LastModifiedTime = m.now()
		out = tbl.Clone()

		return nil
	})
	if !found {
		return nil, notFoundTable(project, datasetID, tableID)
	}

	return out, err
}

// applyTableFields mutates tbl per patch. In replace mode an omitted field is
// cleared; in merge mode it is left intact.
func applyTableFields(tbl *driver.Table, patch *driver.TablePatch, replace bool) {
	if patch.FriendlyName != nil {
		tbl.FriendlyName = *patch.FriendlyName
	} else if replace {
		tbl.FriendlyName = ""
	}

	if patch.Description != nil {
		tbl.Description = *patch.Description
	} else if replace {
		tbl.Description = ""
	}

	if patch.SchemaSet {
		tbl.Schema = (&driver.Table{Schema: patch.Schema}).Clone().Schema
		defaultModes(tbl.Schema)
	} else if replace {
		tbl.Schema = nil
	}

	tbl.Labels = mergeLabels(tbl.Labels, patch.Labels, patch.LabelsSet, replace)

	applyTableSubResources(tbl, patch, replace)
}

// applyTableSubResources applies the partitioning, clustering, view, and
// expiration fields of a table patch.
func applyTableSubResources(tbl *driver.Table, patch *driver.TablePatch, replace bool) {
	if patch.TimePartitioning != nil {
		tp := *patch.TimePartitioning
		tbl.TimePartitioning = &tp
	} else if replace {
		tbl.TimePartitioning = nil
	}

	if patch.ClusteringSet {
		tbl.Clustering = slices.Clone(patch.Clustering)
	} else if replace {
		tbl.Clustering = nil
	}

	if patch.View != nil {
		v := *patch.View
		tbl.View = &v
	} else if replace {
		tbl.View = nil
	}

	if patch.ExpirationTime != nil {
		tbl.ExpirationTime = *patch.ExpirationTime
	} else if replace {
		tbl.ExpirationTime = time.Time{}
	}
}

// tableType resolves a table's type: an explicit non-empty type wins, else a
// view definition implies VIEW, otherwise TABLE.
func tableType(tbl *driver.Table) string {
	if tbl.Type != "" {
		return tbl.Type
	}

	if tbl.View != nil {
		return tableTypeView
	}

	return tableTypeTable
}

// DeleteTable removes the table, or NotFound.
func (m *Mock) DeleteTable(_ context.Context, project, datasetID, tableID string) error {
	entry, ok := m.datasets.Get(dsKey(project, datasetID))
	if !ok {
		return notFoundDataset(project, datasetID)
	}

	if !entry.tables.Delete(tableID) {
		return notFoundTable(project, datasetID, tableID)
	}

	return nil
}

func notFoundTable(project, datasetID, tableID string) error {
	return cerrors.Newf(cerrors.NotFound, "Not found: Table %s:%s.%s", project, datasetID, tableID)
}

const (
	fieldTypeInt64    = "INT64"
	fieldTypeInteger  = "INTEGER"
	fieldTypeFloat64  = "FLOAT64"
	fieldTypeFloat    = "FLOAT"
	fieldTypeBool     = "BOOL"
	fieldTypeBoolean  = "BOOLEAN"
	fieldTypeRecord   = "RECORD"
	fieldTypeStruct   = "STRUCT"
	fieldModeNullable = "NULLABLE"
	fieldModeRequired = "REQUIRED"
)

func isValidFieldType(fieldType string) bool {
	switch strings.ToUpper(strings.TrimSpace(fieldType)) {
	case "STRING", "NUMERIC", "BIGNUMERIC", "DATE", "DATETIME", "TIME",
		"TIMESTAMP", "GEOGRAPHY", "JSON", "BYTES", "INTERVAL", "RANGE",
		fieldTypeInt64, fieldTypeInteger,
		fieldTypeFloat64, fieldTypeFloat,
		fieldTypeBool, fieldTypeBoolean,
		fieldTypeRecord, fieldTypeStruct:
		return true
	default:
		return false
	}
}

func canonicalFieldType(fieldType string) string {
	upper := strings.ToUpper(strings.TrimSpace(fieldType))
	switch upper {
	case fieldTypeInteger:
		return fieldTypeInt64
	case fieldTypeFloat:
		return fieldTypeFloat64
	case fieldTypeBoolean:
		return fieldTypeBool
	case fieldTypeStruct:
		return fieldTypeRecord
	default:
		return upper
	}
}

func canonicalFieldMode(mode string) string {
	upper := strings.ToUpper(strings.TrimSpace(mode))
	if upper == "" {
		return fieldModeNullable
	}

	return upper
}

func validateSchema(fields []driver.Field) error {
	for _, field := range fields {
		if field.Type != "" && !isValidFieldType(field.Type) {
			return cerrors.Newf(cerrors.InvalidArgument, "unknown field type %q", field.Type)
		}

		if err := validateSchema(field.Fields); err != nil {
			return err
		}
	}

	return nil
}

func validateSchemaChange(oldSchema, newSchema []driver.Field) error {
	if err := validateSchema(newSchema); err != nil {
		return err
	}

	newByName := make(map[string]driver.Field, len(newSchema))
	for _, field := range newSchema {
		newByName[strings.ToLower(field.Name)] = field
	}

	// First schema on a schemaless table may include REQUIRED columns;
	// validateSchema above still applies. Only adding REQUIRED to an
	// existing schema is rejected below.
	if len(oldSchema) == 0 {
		return nil
	}

	if err := checkRemovedFields(oldSchema, newByName); err != nil {
		return err
	}

	oldByName := make(map[string]driver.Field, len(oldSchema))
	for _, field := range oldSchema {
		oldByName[strings.ToLower(field.Name)] = field
	}

	if err := checkAppendedFields(oldByName, newSchema); err != nil {
		return err
	}

	for _, newField := range newSchema {
		if err := validateFieldChange(oldByName, &newField); err != nil {
			return err
		}
	}

	return nil
}
