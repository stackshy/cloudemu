// Package bigquery provides an in-memory mock of the GCP BigQuery metadata
// control plane (datasets and tables). It implements the bigquery driver so a
// real google.golang.org/api/bigquery/v2 client, gcloud, or Terraform's
// google_bigquery_dataset / google_bigquery_table resources drive it end to
// end through the GCP wire handler.
package bigquery

import (
	"context"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/services/bigquery/driver"
)

// defaultLocation is the BigQuery dataset location used when a create request
// omits one, matching real BigQuery's default multi-region.
const defaultLocation = "US"

// creatorEmail is recorded as a dataset's creator when the call carries no
// authenticated email, as when authentication is off.
const creatorEmail = "cloudemu@example.com"

// Legacy dataset roles, the form BigQuery stores and returns.
const (
	roleOwner  = "OWNER"
	roleWriter = "WRITER"
	roleReader = "READER"
)

// Compile-time check that Mock implements the BigQuery driver.
var _ driver.BigQuery = (*Mock)(nil)

// datasetEntry is a stored dataset together with its tables. The mutex guards
// both info and tables so a dataset patch and a concurrent table insert stay
// consistent.
type datasetEntry struct {
	info   driver.Dataset
	tables *memstore.Store[*driver.Table] //clonegen:share
}

// Mock is the in-memory BigQuery metadata backend.
type Mock struct {
	datasets *memstore.Store[*datasetEntry]
	opts     *config.Options

	writes *memstore.Counter // of the whole state, for Generation
}

// New returns an empty BigQuery mock.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:   writes,
		datasets: memstore.New[*datasetEntry](counted),
		opts:     opts,
	}
}

// now returns the provider clock's current time.
func (m *Mock) now() time.Time {
	return m.opts.Clock.Now().UTC()
}

// newEtag returns a fresh opaque optimistic-concurrency tag.
func newEtag() string {
	return idgen.GenerateID("etag-")
}

// checkEtag refuses an edit based on an etag precondition that is not the
// current one. A non-empty ifMatch takes precedence over the body etag; the
// single wildcard "*" matches any current etag. When ifMatch is empty, no body
// etag or "*" also matches any current etag.
func checkEtag(current, etag string, ifMatch []string) error {
	if len(ifMatch) == 0 {
		if etag == "" || etag == "*" || etag == current {
			return nil
		}
	} else if (len(ifMatch) == 1 && ifMatch[0] == "*") || slices.Contains(ifMatch, current) {
		return nil
	}

	return cerrors.NewReason(cerrors.FailedPrecondition, driver.ReasonConditionNotMet, "Precondition check failed.")
}

// dsKey scopes a dataset by project so two projects can share a dataset id.
func dsKey(project, datasetID string) string {
	return project + "\x00" + datasetID
}

// InsertDataset creates a dataset under project.
func (m *Mock) InsertDataset(ctx context.Context, project string, ds *driver.Dataset) (*driver.Dataset, error) {
	if err := checkNewDataset(project, ds); err != nil {
		return nil, err
	}

	now := m.now()
	stored := ds.Clone()
	stored.ProjectID = project
	stored.Location = firstNonEmpty(canonicalLocation(ds.Location), defaultLocation)
	stored.Etag = newEtag()
	stored.CreationTime = now
	stored.LastModifiedTime = now

	if len(stored.Access) == 0 {
		stored.Access = defaultAccess(ctx)
	} else {
		normalizeAccessRoles(stored.Access)
	}

	entry := &datasetEntry{info: *stored.Clone(), tables: memstore.New[*driver.Table](memstore.WithCounter(m.writes))}

	if !m.datasets.SetIfAbsent(dsKey(project, ds.DatasetID), entry) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "dataset %s:%s already exists", project, ds.DatasetID)
	}

	return stored, nil
}

// normalizeAccessRoles applies the three legacy mappings in the Dataset
// access[].role reference to a provider-owned access list.
func normalizeAccessRoles(access []driver.AccessEntry) {
	for i := range access {
		switch access[i].Role {
		case "roles/bigquery.dataOwner":
			access[i].Role = roleOwner
		case "roles/bigquery.dataEditor":
			access[i].Role = roleWriter
		case "roles/bigquery.dataViewer":
			access[i].Role = roleReader
		}
	}
}

// defaultAccess is the access list BigQuery gives a dataset created without one.
// Its user entry names the creator.
func defaultAccess(ctx context.Context) []driver.AccessEntry {
	creator := creatorEmail
	if p, ok := authctx.GCPPrincipalFrom(ctx); ok && p.Email != "" {
		creator = p.Email
	}

	return []driver.AccessEntry{
		{Role: roleWriter, SpecialGroup: "projectWriters"},
		{Role: roleOwner, SpecialGroup: "projectOwners"},
		{Role: roleOwner, UserByEmail: creator},
		{Role: roleReader, SpecialGroup: "projectReaders"},
	}
}

// GetDataset returns the dataset, or NotFound.
func (m *Mock) GetDataset(_ context.Context, project, datasetID string) (*driver.Dataset, error) {
	entry, ok := m.datasets.Get(dsKey(project, datasetID))
	if !ok {
		return nil, notFoundDataset(project, datasetID)
	}

	return entry.info.Clone(), nil
}

// GetDatasetView returns the part of the dataset that view selects.
//
//cloudemu:name GetDataset
func (m *Mock) GetDatasetView(ctx context.Context, project, datasetID, view string) (*driver.Dataset, error) {
	ds, err := m.GetDataset(ctx, project, datasetID)
	if err != nil {
		return nil, err
	}

	switch view {
	case "", driver.DatasetViewUnspecified, driver.DatasetViewBasic, driver.DatasetViewBasicReplica, driver.DatasetViewFull:
	case driver.DatasetViewMetadata:
		ds.Access = nil
	case driver.DatasetViewACL:
		ds = &driver.Dataset{
			ProjectID: ds.ProjectID, DatasetID: ds.DatasetID, Etag: ds.Etag, Access: ds.Access,
			CreationTime: ds.CreationTime, LastModifiedTime: ds.LastModifiedTime,
		}
	default:
		return nil, invalidValue("datasetView", view)
	}

	return ds, nil
}

// ListDatasets returns every dataset in project ordered by datasetId.
func (m *Mock) ListDatasets(_ context.Context, project string) ([]*driver.Dataset, error) {
	var out []*driver.Dataset

	for _, entry := range m.datasets.All() {
		if entry.info.ProjectID == project {
			out = append(out, entry.info.Clone())
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].DatasetID < out[j].DatasetID })

	return out, nil
}

// PatchDataset merges the supplied fields into the dataset.
func (m *Mock) PatchDataset(
	_ context.Context, project, datasetID string, patch *driver.DatasetPatch,
) (*driver.Dataset, error) {
	return m.applyDataset(project, datasetID, patch, false)
}

// UpdateDataset replaces the dataset's mutable fields.
func (m *Mock) UpdateDataset(
	_ context.Context, project, datasetID string, patch *driver.DatasetPatch,
) (*driver.Dataset, error) {
	return m.applyDataset(project, datasetID, patch, true)
}

// applyDataset applies a patch (merge) or update (replace) to a dataset.
func (m *Mock) applyDataset(
	project, datasetID string, patch *driver.DatasetPatch, replace bool,
) (*driver.Dataset, error) {
	if patch == nil {
		patch = &driver.DatasetPatch{}
	}

	var out *driver.Dataset

	found, err := m.datasets.Mutate(dsKey(project, datasetID), func(p **datasetEntry) error {
		info := &(*p).info

		if err := checkEtag(info.Etag, patch.Etag, patch.IfMatch); err != nil {
			return err
		}

		if err := checkDatasetPatch(info, patch, replace); err != nil {
			return err
		}

		applyDatasetFields(info, patch, replace)
		info.Etag = newEtag()
		info.LastModifiedTime = m.now()
		out = info.Clone()

		return nil
	})
	if !found {
		return nil, notFoundDataset(project, datasetID)
	}

	return out, err
}

// DeleteDataset removes the dataset, failing when non-empty unless deleteContents.
func (m *Mock) DeleteDataset(_ context.Context, project, datasetID string, deleteContents bool) error {
	key := dsKey(project, datasetID)

	entry, ok := m.datasets.Get(key)
	if !ok {
		return notFoundDataset(project, datasetID)
	}

	if entry.tables.Len() > 0 && !deleteContents {
		return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.ReasonDatasetInUse,
			"dataset %s:%s is still in use; set deleteContents to delete it with its tables", project, datasetID)
	}

	m.datasets.Delete(key)

	return nil
}

// checkLocationUnchanged rejects a request that would move the dataset: its
// location is fixed at creation. An omitted or empty location keeps it.
func checkLocationUnchanged(info *driver.Dataset, location *string) error {
	if location == nil || *location == "" || strings.EqualFold(*location, info.Location) {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value for location: %s. Dataset %s:%s is in location %s, which cannot be changed after creation",
		*location, info.ProjectID, info.DatasetID, info.Location)
}

// applyDatasetFields mutates info per patch. In replace mode an omitted
// (nil/unset) field is cleared; in merge mode an omitted field is left intact.
// The location is immutable, so neither mode touches it, and the access list
// changes only when the request supplies one: a replace that omits it must not
// leave the dataset without an owner.
func applyDatasetFields(info *driver.Dataset, patch *driver.DatasetPatch, replace bool) {
	applyString(&info.FriendlyName, patch.FriendlyName, replace)
	applyString(&info.Description, patch.Description, replace)
	applyInt64(&info.DefaultTableExpirationMs, patch.DefaultTableExpirationMs, replace)
	applyInt64(&info.DefaultPartitionExpirationMs, patch.DefaultPartitionExpirationMs, replace)

	info.Labels = mergeLabels(info.Labels, labelsPatch{patch.Labels, patch.LabelsRemoved, patch.LabelsSet}, replace)

	if patch.AccessSet || patch.Access != nil {
		info.Access = (&driver.Dataset{Access: patch.Access}).Clone().Access
		normalizeAccessRoles(info.Access)
	}
}

// applyString sets *dst from src when supplied; on replace it clears an omitted
// value, on merge it leaves it intact.
func applyString(dst, src *string, replace bool) {
	switch {
	case src != nil:
		*dst = *src
	case replace:
		*dst = ""
	}
}

// applyInt64 is applyString for an int64 field.
func applyInt64(dst, src *int64, replace bool) {
	switch {
	case src != nil:
		*dst = *src
	case replace:
		*dst = 0
	}
}

// labelsPatch is the labels part of a dataset or table patch.
type labelsPatch struct {
	values  map[string]string
	removed []string
	set     bool
}

// mergeLabels applies a labels patch: replace swaps the whole map; merge
// overlays the supplied values on the existing map and deletes the removed
// keys, or every key when the request sent null for the labels object.
func mergeLabels(existing map[string]string, patch labelsPatch, replace bool) map[string]string {
	if replace {
		return maps.Clone(patch.values)
	}

	if !patch.set {
		return existing
	}

	if patch.values == nil && patch.removed == nil {
		return nil
	}

	out := maps.Clone(existing)
	if out == nil {
		out = map[string]string{}
	}

	for k, v := range patch.values {
		out[k] = v
	}

	for _, k := range patch.removed {
		delete(out, k)
	}

	if len(out) == 0 {
		return nil
	}

	return out
}

func notFoundDataset(project, datasetID string) error {
	return cerrors.Newf(cerrors.NotFound, "Not found: Dataset %s:%s", project, datasetID)
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}

	return b
}
