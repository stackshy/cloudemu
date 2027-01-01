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
	if err := checkNewTable(project, datasetID, tbl); err != nil {
		return nil, err
	}

	entry, ok := m.datasets.Get(dsKey(project, datasetID))
	if !ok {
		return nil, notFoundDataset(project, datasetID)
	}

	now := m.now()
	stored := tbl.Clone()
	stored.ProjectID = project
	stored.DatasetID = datasetID
	defaultModes(stored.Schema)
	stored.Type = tableType(tbl)
	stored.View = mergeView(nil, tbl.View, true)
	upperEnums(stored.Schema)
	stored.Etag = newEtag()
	stored.CreationTime = now
	stored.LastModifiedTime = now

	if stored.TimePartitioning != nil && entry.info.DefaultPartitionExpirationMs > 0 {
		if stored.TimePartitioning.ExpirationMs == 0 {
			stored.TimePartitioning.ExpirationMs = entry.info.DefaultPartitionExpirationMs
		}
	} else if lifetime := entry.info.DefaultTableExpirationMs; stored.ExpirationTime.IsZero() && lifetime > 0 {
		// Snapshots encode time.Time as RFC 3339. Check before adding the
		// lifetime so even the largest int64 cannot wrap the deadline.
		const maxSnapshotYear = 9999

		limit := time.Date(maxSnapshotYear+1, time.January, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
		if now.UnixMilli() >= limit-lifetime {
			return nil, invalidf("Invalid value for defaultTableExpirationMs: %d. The table expiration exceeds year %d", lifetime, maxSnapshotYear)
		}

		stored.ExpirationTime = time.UnixMilli(now.UnixMilli() + lifetime).UTC()
	}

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

// checkAppendedFields rejects new columns inserted before existing
// ones; BigQuery only allows appending columns at the end.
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

// GetTableView returns the part of the table that view selects.
//
//cloudemu:name GetTable
func (m *Mock) GetTableView(ctx context.Context, project, datasetID, tableID, view string) (*driver.Table, error) {
	tbl, err := m.GetTable(ctx, project, datasetID, tableID)
	if err != nil {
		return nil, err
	}

	switch view {
	case "", driver.TableViewUnspecified, driver.TableViewStorageStats, driver.TableViewFull:
	case driver.TableViewBasic:
		tbl.NumRows, tbl.NumBytes, tbl.LastModifiedTime = 0, 0, time.Time{}
	default:
		return nil, invalidValue("view", view)
	}

	return tbl, nil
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

		if err := checkEtag(tbl.Etag, patch.Etag, patch.IfMatch); err != nil {
			return err
		}

		if err := checkTablePatch(tbl, patch, replace); err != nil {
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
		upperEnums(tbl.Schema)
	} else if replace {
		tbl.Schema = nil
	}

	tbl.Labels = mergeLabels(tbl.Labels, labelsPatch{patch.Labels, patch.LabelsRemoved, patch.LabelsSet}, replace)

	applyTableSubResources(tbl, patch, replace)
}

// applyTableSubResources applies the partitioning, clustering, view, and
// expiration fields of a table patch.
func applyTableSubResources(tbl *driver.Table, patch *driver.TablePatch, replace bool) {
	tbl.TimePartitioning = mergeTimePartitioning(tbl.TimePartitioning, patch, replace)

	if patch.ClusteringSet {
		tbl.Clustering = slices.Clone(patch.Clustering)
	} else if replace {
		tbl.Clustering = nil
	}

	if patch.View != nil {
		tbl.View = mergeView(tbl.View, patch.View, replace)
	} else if tbl.View != nil && (patch.ViewSet || replace) {
		tbl.View = nil

		if tbl.Type == tableTypeView {
			tbl.Type = tableTypeTable
		}
	}

	if patch.ExpirationTime != nil {
		tbl.ExpirationTime = *patch.ExpirationTime
	} else if replace {
		tbl.ExpirationTime = time.Time{}
	}
}

// mergeTimePartitioning preserves omitted fields on PATCH, and PUT replaces the
// entire specification. BigQuery cannot change the partitioning scheme of a
// table in place, so a PATCH with null leaves it as it is.
func mergeTimePartitioning(existing *driver.TimePartitioning, patch *driver.TablePatch, replace bool) *driver.TimePartitioning {
	if patch.TimePartitioning == nil {
		if replace {
			return nil
		}

		return existing
	}

	out := *patch.TimePartitioning
	if existing == nil || replace {
		return &out
	}

	if !patch.PartitionTypeSet {
		out.Type = firstNonEmpty(out.Type, existing.Type)
	}

	if !patch.PartitionFieldSet {
		out.Field = firstNonEmpty(out.Field, existing.Field)
	}

	if !patch.PartitionExpirationSet {
		out.ExpirationMs = cmp.Or(out.ExpirationMs, existing.ExpirationMs)
	}

	return &out
}

// mergeView returns the view a table has after it is given v. A replace, or the
// first view of a table, takes v as it is; a merge keeps the fields v omits.
// Views use legacy SQL unless told otherwise.
func mergeView(existing, v *driver.ViewDefinition, replace bool) *driver.ViewDefinition {
	if v == nil {
		return nil
	}

	out := *v

	if existing != nil && !replace {
		out.Query = firstNonEmpty(v.Query, existing.Query)

		if out.UseLegacySQLOmitted {
			out.UseLegacySQL, out.UseLegacySQLOmitted = existing.UseLegacySQL, false
		}
	}

	if out.UseLegacySQLOmitted {
		out.UseLegacySQL, out.UseLegacySQLOmitted = true, false
	}

	return &out
}

// upperEnums writes every type and mode of a schema in upper case, the form
// BigQuery returns whatever case the request used.
func upperEnums(fields []driver.Field) {
	for i := range fields {
		fields[i].Type = strings.ToUpper(strings.TrimSpace(fields[i].Type))
		fields[i].Mode = strings.ToUpper(fields[i].Mode)
		upperEnums(fields[i].Fields)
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

// validateSchemaChange compares a validated schema with the stored one.
func validateSchemaChange(oldSchema, newSchema []driver.Field) error {
	// Only adding REQUIRED to an existing schema is forbidden.
	if len(oldSchema) == 0 {
		return nil
	}

	newByName := make(map[string]driver.Field, len(newSchema))
	for _, field := range newSchema {
		newByName[strings.ToLower(field.Name)] = field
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
