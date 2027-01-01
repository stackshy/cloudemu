package bigquery

import (
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/bigquery/driver"
)

// Limits BigQuery documents for datasets, tables, and their labels.
const (
	maxIDLength          = 1024
	maxFieldNameLength   = 300
	maxRecordDepth       = 15
	maxClusteringFields  = 4
	maxLabels            = 64
	maxLabelLength       = 63
	minTableExpirationMs = 3600000 // one hour
	maxSnapshotYear      = 9999    // snapshots encode time.Time as RFC 3339
)

// flexibleNameSymbols are the symbols a column name may hold besides letters,
// numbers, marks, connectors, dashes, and white space.
const flexibleNameSymbols = "&%=+:'<>#|"

func invalidf(format string, args ...any) error {
	return cerrors.Newf(cerrors.InvalidArgument, format, args...)
}

func invalidValue(field, value string) error {
	return invalidf("Invalid value for %s: %s is not a valid value", field, value)
}

// checkNewDataset validates an insert request for a dataset under project.
func checkNewDataset(project string, ds *driver.Dataset) error {
	if ds == nil || ds.DatasetID == "" {
		return invalidf("datasetReference.datasetId is required")
	}

	if err := checkReference("datasetReference.projectId", ds.ProjectID, project); err != nil {
		return err
	}

	if utf8.RuneCountInString(ds.DatasetID) > maxIDLength || strings.ContainsFunc(ds.DatasetID, notDatasetIDChar) {
		return invalidf("Invalid dataset ID %q. Dataset IDs must be alphanumeric (plus underscores) and must be at most %d characters long",
			ds.DatasetID, maxIDLength)
	}

	if ds.Location != "" && canonicalLocation(ds.Location) == "" {
		return invalidValue("location", ds.Location)
	}

	if err := checkLabels(ds.Labels, len(ds.Labels)); err != nil {
		return err
	}

	return checkDatasetFields(ds.DefaultTableExpirationMs, ds.DefaultPartitionExpirationMs, ds.Access)
}

// checkDatasetPatch validates the fields a patch or update of info supplies.
func checkDatasetPatch(info *driver.Dataset, patch *driver.DatasetPatch, replace bool) error {
	if ref := patch.Reference; ref != nil {
		if err := checkReference("datasetReference.projectId", ref.ProjectID, info.ProjectID); err != nil {
			return err
		}

		if err := checkReference("datasetReference.datasetId", ref.DatasetID, info.DatasetID); err != nil {
			return err
		}
	}

	if err := checkLocationUnchanged(info, patch.Location); err != nil {
		return err
	}

	labels := labelsPatch{patch.Labels, patch.LabelsRemoved, patch.LabelsSet}
	if err := checkLabels(patch.Labels, len(mergeLabels(info.Labels, labels, replace))); err != nil {
		return err
	}

	var expirationMs, partitionExpirationMs int64
	if patch.DefaultTableExpirationMs != nil {
		expirationMs = *patch.DefaultTableExpirationMs
	}

	if patch.DefaultPartitionExpirationMs != nil {
		partitionExpirationMs = *patch.DefaultPartitionExpirationMs
	}

	return checkDatasetFields(expirationMs, partitionExpirationMs, patch.Access)
}

// checkDatasetFields validates the default table and partition expirations
// (0 means none) and the access roles.
func checkDatasetFields(expirationMs, partitionExpirationMs int64, access []driver.AccessEntry) error {
	if expirationMs != 0 && expirationMs < minTableExpirationMs {
		return invalidf("Invalid value for defaultTableExpirationMs: %d. The minimum is %d milliseconds (one hour)",
			expirationMs, minTableExpirationMs)
	}

	if partitionExpirationMs < 0 {
		return invalidf("Invalid value for defaultPartitionExpirationMs: %d. It must be positive", partitionExpirationMs)
	}

	for i := range access {
		if !validRole(access[i].Role) {
			return invalidValue("access.role", access[i].Role)
		}
	}

	return nil
}

// checkNewTable validates an insert request for a table under project/datasetID.
func checkNewTable(project, datasetID string, tbl *driver.Table) error {
	if tbl == nil || tbl.TableID == "" {
		return invalidf("tableReference.tableId is required")
	}

	if err := checkReference("tableReference.projectId", tbl.ProjectID, project); err != nil {
		return err
	}

	if err := checkReference("tableReference.datasetId", tbl.DatasetID, datasetID); err != nil {
		return err
	}

	if len(tbl.TableID) > maxIDLength || strings.ContainsFunc(tbl.TableID, notTableIDChar) {
		return invalidf("Invalid table ID %q. Table IDs must contain only letters, marks, numbers, connectors, dashes, or spaces "+
			"and must be at most %d UTF-8 bytes long", tbl.TableID, maxIDLength)
	}

	if err := checkLabels(tbl.Labels, len(tbl.Labels)); err != nil {
		return err
	}

	if err := checkTableFields(tbl.Schema, tbl.TimePartitioning, tbl.Clustering); err != nil {
		return err
	}

	if err := checkViewQuery(tbl.View); err != nil {
		return err
	}

	return checkExpiration(tbl.ExpirationTime)
}

// checkViewQuery rejects a view that has no SQL. A nil view is no view.
func checkViewQuery(view *driver.ViewDefinition) error {
	if view != nil && view.Query == "" {
		return invalidf("view.query is required")
	}

	return nil
}

// checkExpiration rejects a table expiration that a snapshot cannot encode.
// The zero time means no expiration.
func checkExpiration(t time.Time) error {
	if year := t.Year(); year < 0 || year > maxSnapshotYear {
		return invalidf("Invalid value for expirationTime: %d. The table expiration exceeds year %d", t.UnixMilli(), maxSnapshotYear)
	}

	return nil
}

// checkTablePatch validates the fields a patch or update of tbl supplies.
func checkTablePatch(tbl *driver.Table, patch *driver.TablePatch, replace bool) error {
	if err := checkTableReference(tbl, patch.Reference); err != nil {
		return err
	}

	labels := labelsPatch{patch.Labels, patch.LabelsRemoved, patch.LabelsSet}
	if err := checkLabels(patch.Labels, len(mergeLabels(tbl.Labels, labels, replace))); err != nil {
		return err
	}

	if patch.ViewQueryNull {
		return invalidf("view.query is required")
	}

	tp := mergeTimePartitioning(tbl.TimePartitioning, patch, replace)

	if err := checkTableFields(patch.Schema, tp, patch.Clustering); err != nil {
		return err
	}

	// A new partitioning scheme requires a copy of the table. Only the
	// expiration can change in place.
	if !samePartitioningScheme(tbl.TimePartitioning, tp) {
		return invalidf("Cannot change the timePartitioning type or field of an existing table")
	}

	// A patch that only changes the dialect keeps the stored query.
	if patch.View != nil {
		if err := checkViewQuery(mergeView(tbl.View, patch.View, replace)); err != nil {
			return err
		}
	}

	if patch.ExpirationTime != nil {
		return checkExpiration(*patch.ExpirationTime)
	}

	return nil
}

// checkTableReference rejects a patch whose tableReference names another table
// than tbl. A nil ref names none.
func checkTableReference(tbl *driver.Table, ref *driver.TableReference) error {
	if ref == nil {
		return nil
	}

	if err := checkReference("tableReference.projectId", ref.ProjectID, tbl.ProjectID); err != nil {
		return err
	}

	if err := checkReference("tableReference.datasetId", ref.DatasetID, tbl.DatasetID); err != nil {
		return err
	}

	return checkReference("tableReference.tableId", ref.TableID, tbl.TableID)
}

func samePartitioningScheme(old, next *driver.TimePartitioning) bool {
	if old == nil || next == nil {
		return old == next
	}

	return old.Type == next.Type && old.Field == next.Field
}

func checkTableFields(schema []driver.Field, tp *driver.TimePartitioning, clustering []string) error {
	if err := checkSchema(schema, 0); err != nil {
		return err
	}

	if len(clustering) > maxClusteringFields {
		return invalidf("Invalid value for clustering.fields: %d fields. A table can have at most %d clustering fields",
			len(clustering), maxClusteringFields)
	}

	if tp == nil {
		return nil
	}

	switch tp.Type {
	case "HOUR", "DAY", "MONTH", "YEAR":
	case "":
		return invalidf("timePartitioning.type is required")
	default:
		return invalidValue("timePartitioning.type", tp.Type)
	}

	if tp.ExpirationMs < 0 {
		return invalidf("Invalid value for timePartitioning.expirationMs: %d. It must be positive", tp.ExpirationMs)
	}

	return nil
}

// checkSchema validates a field list nested under depth RECORD fields. Field
// names are unique in their list, whatever their case.
func checkSchema(fields []driver.Field, depth int) error {
	seen := make(map[string]bool, len(fields))

	for i := range fields {
		f := &fields[i]

		if err := checkFieldName(f.Name, depth); err != nil {
			return err
		}

		key := strings.ToLower(f.Name)
		if seen[key] {
			return invalidf("Field %s already exists in schema", f.Name)
		}

		seen[key] = true

		if err := checkFieldType(f, depth); err != nil {
			return err
		}
	}

	return nil
}

func checkFieldName(name string, depth int) error {
	if name == "" {
		return invalidf("Invalid field name: a schema field name is required")
	}

	if utf8.RuneCountInString(name) > maxFieldNameLength || strings.ContainsFunc(name, notFieldNameChar) {
		return invalidf("Invalid field name %q. Fields must contain the allowed characters, and be at most %d characters long. "+
			"For allowed characters, please refer to https://cloud.google.com/bigquery/docs/schemas#column_names",
			name, maxFieldNameLength)
	}

	if depth > 0 {
		return nil
	}

	for _, prefix := range reservedColumnPrefixes() {
		if strings.HasPrefix(strings.ToUpper(name), prefix) {
			return invalidf("Invalid field name %q. The field name prefix %s is reserved", name, prefix)
		}
	}

	return nil
}

// checkFieldType validates a field's type and mode, and the nested fields a
// RECORD needs.
func checkFieldType(f *driver.Field, depth int) error {
	if f.Type == "" {
		return invalidf("Field %s has no type: schema field type is required", f.Name)
	}

	switch strings.ToUpper(f.Mode) {
	case "", "NULLABLE", "REQUIRED", "REPEATED":
	default:
		return invalidValue("mode", f.Mode)
	}

	if !isValidFieldType(f.Type) {
		return invalidf("unknown field type %q", f.Type)
	}

	if canonicalFieldType(f.Type) != fieldTypeRecord {
		if len(f.Fields) != 0 {
			return invalidf("Field %s must be a RECORD to contain nested fields", f.Name)
		}

		return nil
	}

	if len(f.Fields) == 0 {
		return invalidf("Field %s is type RECORD but has no schema", f.Name)
	}

	if depth == maxRecordDepth {
		return invalidf("Schema nested too deeply: field %s exceeds the %d-level nesting limit", f.Name, maxRecordDepth)
	}

	return checkSchema(f.Fields, depth+1)
}

// checkReference rejects a request whose body names another resource than its
// URL. A reference field the body omits is fine.
func checkReference(field, got, want string) error {
	if got == "" || got == want {
		return nil
	}

	return invalidf("Invalid value for %s: %q in the request body does not agree with %q in the request URL", field, got, want)
}

// checkLabels validates the labels a request supplies; total is the number the
// resource would then hold.
func checkLabels(labels map[string]string, total int) error {
	if total > maxLabels {
		return invalidf("Too many labels: %d. A resource can have at most %d labels", total, maxLabels)
	}

	for _, k := range slices.Sorted(maps.Keys(labels)) {
		first, _ := utf8.DecodeRuneInString(k)
		if !unicode.IsLetter(first) || !validLabelText(k) {
			return invalidf("Invalid label key %q. Label keys must start with a lowercase letter, contain only lowercase letters, "+
				"numbers, underscores, and dashes, and be at most %d characters long", k, maxLabelLength)
		}

		if v := labels[k]; !validLabelText(v) {
			return invalidf("Invalid label value %q for key %q. Label values must contain only lowercase letters, "+
				"numbers, underscores, and dashes, and be at most %d characters long", v, k, maxLabelLength)
		}
	}

	return nil
}

// validLabelText reports whether s fits a label key or value. International
// letters are allowed, upper case is not.
func validLabelText(s string) bool {
	return utf8.RuneCountInString(s) <= maxLabelLength && !strings.ContainsFunc(s, func(r rune) bool {
		return r != '_' && r != '-' && (unicode.IsUpper(r) || !unicode.In(r, unicode.L, unicode.M, unicode.N))
	})
}

func notDatasetIDChar(r rune) bool {
	return r != '_' && (r > unicode.MaxASCII || !unicode.IsLetter(r) && !unicode.IsDigit(r))
}

func notTableIDChar(r rune) bool {
	return !unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.Pc, unicode.Pd, unicode.Zs)
}

func notFieldNameChar(r rune) bool {
	return !unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.Pc, unicode.Pd, unicode.White_Space) &&
		!strings.ContainsRune(flexibleNameSymbols, r)
}

// validRole accepts the legacy dataset roles and IAM role names, predefined or
// custom. A grant to a view, routine, or dataset has no role.
func validRole(role string) bool {
	switch role {
	case "", roleOwner, roleWriter, roleReader:
		return true
	}

	parent, name, ok := strings.Cut(role, "roles/")

	return ok && name != "" &&
		(parent == "" || strings.HasPrefix(parent, "projects/") || strings.HasPrefix(parent, "organizations/"))
}

// reservedColumnPrefixes lists the prefixes no column name may start with.
func reservedColumnPrefixes() []string {
	return []string{
		"_TABLE_", "_FILE_", "_PARTITION", "_ROW_TIMESTAMP", "__ROOT__", "_COLIDENTIFIER",
		"_CHANGE_SEQUENCE_NUMBER", "_CHANGE_TYPE", "_CHANGE_TIMESTAMP",
	}
}

// canonicalLocation returns the BigQuery name of location, matched in any case,
// or "" when BigQuery has no such location.
func canonicalLocation(location string) string {
	i := slices.IndexFunc(locations(), func(l string) bool { return strings.EqualFold(l, location) })
	if i < 0 {
		return ""
	}

	return locations()[i]
}

// locations lists the multi-regions, regions, and BigQuery Omni regions of
// https://cloud.google.com/bigquery/docs/locations.
func locations() []string {
	return []string{
		defaultLocation, "EU",
		"africa-south1",
		"asia-east1", "asia-east2", "asia-northeast1", "asia-northeast2", "asia-northeast3", "asia-south1", "asia-south2",
		"asia-southeast1", "asia-southeast2", "asia-southeast3", "australia-southeast1", "australia-southeast2",
		"europe-central2", "europe-north1", "europe-north2", "europe-southwest1", "europe-west1", "europe-west2", "europe-west3",
		"europe-west4", "europe-west6", "europe-west8", "europe-west9", "europe-west10", "europe-west12",
		"me-central1", "me-central2", "me-west1",
		"northamerica-northeast1", "northamerica-northeast2", "northamerica-south1", "southamerica-east1", "southamerica-west1",
		"us-central1", "us-central2", "us-east1", "us-east4", "us-east5", "us-south1", "us-west1", "us-west2", "us-west3", "us-west4",
		"aws-ap-northeast-2", "aws-ap-southeast-2", "aws-eu-central-1", "aws-eu-west-1", "aws-us-east-1", "aws-us-west-2",
		"azure-eastus2",
	}
}
