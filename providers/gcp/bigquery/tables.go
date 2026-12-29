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

// validFieldTypes are the BigQuery field types, with the legacy aliases
// INTEGER, FLOAT and BOOLEAN that the REST API also accepts.
var validFieldTypes = map[string]bool{
	"BIGNUMERIC": true, "BOOLEAN": true, "BOOL": true, "BYTES": true,
	"DATE": true, "DATETIME": true, "FLOAT": true, "FLOAT64": true,
	"GEOGRAPHY": true, "INTEGER": true, "INTERVAL": true, "INT64": true,
	"JSON": true, "NUMERIC": true, "RANGE": true, "RECORD": true,
	"STRING": true, "STRUCT": true, "TIME": true, "TIMESTAMP": true,
}

// canonicalFieldType folds the legacy type aliases onto the standard names,
// so INTEGER and INT64 compare as the same type.
func canonicalFieldType(fieldType string) string {
	switch strings.ToUpper(fieldType) {
	case "INTEGER":
		return "INT64"
	case "FLOAT":
		return "FLOAT64"
	case "BOOLEAN":
		return "BOOL"
	case "STRUCT":
		return "RECORD"
	default:
		return strings.ToUpper(fieldType)
	}
}

// validateSchema refuses a field whose type BigQuery does not know, nested
// RECORD fields included. An empty type is left alone: existing tables
// already carry fields that name none.
func validateSchema(fields []driver.Field) error {
	for _, field := range fields {
		if field.Type != "" && !validFieldTypes[strings.ToUpper(field.Type)] {
			return cerrors.Newf(cerrors.InvalidArgument,
				"invalid field type %q for field %q", field.Type, field.Name)
		}

		if err := validateSchema(field.Fields); err != nil {
			return err
		}
	}

	return nil
}

// validateSchemaChange refuses the schema changes BigQuery refuses on
// patch/update: adding a REQUIRED column, and changing the type of a column
// that already exists. Adding a NULLABLE column and relaxing REQUIRED to
// NULLABLE stay allowed.
func validateSchemaChange(oldSchema, newSchema []driver.Field) error {
	if err := validateSchema(newSchema); err != nil {
		return err
	}

	oldByName := make(map[string]driver.Field, len(oldSchema))
	for _, field := range oldSchema {
		oldByName[strings.ToLower(field.Name)] = field
	}

	for _, field := range newSchema {
		old, exists := oldByName[strings.ToLower(field.Name)]
		if !exists {
			if strings.EqualFold(field.Mode, "REQUIRED") {
				return cerrors.Newf(cerrors.InvalidArgument,
					"cannot add required field %q to an existing table", field.Name)
			}

			continue
		}

		if canonicalFieldType(old.Type) != canonicalFieldType(field.Type) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"cannot change the type of field %q from %s to %s", field.Name, old.Type, field.Type)
		}

		if err := validateSchemaChange(old.Fields, field.Fields); err != nil {
			return err
		}
	}
return nil
}
