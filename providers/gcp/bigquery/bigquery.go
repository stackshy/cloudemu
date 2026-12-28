// Package bigquery provides an in-memory mock of the GCP BigQuery metadata
// control plane (datasets and tables). It implements the bigquery driver so a
// real google.golang.org/api/bigquery/v2 client, gcloud, or Terraform's
// google_bigquery_dataset / google_bigquery_table resources drive it end to
// end through the GCP wire handler.
package bigquery

import (
	"context"
	"maps"
	"sort"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/bigquery/driver"
)

// defaultLocation is the BigQuery dataset location used when a create request
// omits one, matching real BigQuery's default multi-region.
const defaultLocation = "US"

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

// now returns the provider clock's current time (real clock when unset).
func (m *Mock) now() time.Time {
	if m.opts != nil && m.opts.Clock != nil {
		return m.opts.Clock.Now().UTC()
	}

	return time.Now().UTC()
}

// newEtag returns a fresh opaque optimistic-concurrency tag.
func newEtag() string {
	return idgen.GenerateID("etag-")
}

// checkEtag refuses an edit based on an etag that is not the current one. No
// etag, or "*", means the edit does not depend on one.
func checkEtag(want, current string) error {
	if want == "" || want == "*" || want == current {
		return nil
	}

	return cerrors.NewReason(cerrors.FailedPrecondition, driver.ReasonConditionNotMet, "Precondition check failed.")
}

// dsKey scopes a dataset by project so two projects can share a dataset id.
func dsKey(project, datasetID string) string {
	return project + "\x00" + datasetID
}

// InsertDataset creates a dataset under project.
func (m *Mock) InsertDataset(_ context.Context, project string, ds *driver.Dataset) (*driver.Dataset, error) {
	if ds == nil || ds.DatasetID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "datasetReference.datasetId is required")
	}

	now := m.now()
	stored := ds.Clone()
	stored.ProjectID = project
	stored.Location = firstNonEmpty(ds.Location, defaultLocation)
	stored.Etag = newEtag()
	stored.CreationTime = now
	stored.LastModifiedTime = now

	entry := &datasetEntry{info: *stored.Clone(), tables: memstore.New[*driver.Table](memstore.WithCounter(m.writes))}

	if !m.datasets.SetIfAbsent(dsKey(project, ds.DatasetID), entry) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "dataset %s:%s already exists", project, ds.DatasetID)
	}

	return stored, nil
}

// GetDataset returns the dataset, or NotFound.
func (m *Mock) GetDataset(_ context.Context, project, datasetID string) (*driver.Dataset, error) {
	entry, ok := m.datasets.Get(dsKey(project, datasetID))
	if !ok {
		return nil, notFoundDataset(project, datasetID)
	}

	return entry.info.Clone(), nil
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

		if err := checkEtag(patch.Etag, info.Etag); err != nil {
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

// applyDatasetFields mutates info per patch. In replace mode an omitted
// (nil/unset) field is cleared; in merge mode an omitted field is left intact.
func applyDatasetFields(info *driver.Dataset, patch *driver.DatasetPatch, replace bool) {
	applyString(&info.FriendlyName, patch.FriendlyName, replace)
	applyString(&info.Description, patch.Description, replace)
	applyInt64(&info.DefaultTableExpirationMs, patch.DefaultTableExpirationMs, replace)

	// Location is immutable in BigQuery: honor an explicit value but never
	// clear it on a replace.
	if patch.Location != nil && *patch.Location != "" {
		info.Location = *patch.Location
	}

	info.Labels = mergeLabels(info.Labels, patch.Labels, patch.LabelsSet, replace)

	if patch.AccessSet || replace {
		info.Access = (&driver.Dataset{Access: patch.Access}).Clone().Access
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

// mergeLabels applies a labels patch: replace swaps the whole map; merge
// overlays supplied keys (a nil value deletes that key) onto the existing map.
func mergeLabels(existing, patch map[string]string, set, replace bool) map[string]string {
	if replace {
		return maps.Clone(patch)
	}

	if !set {
		return existing
	}

	out := maps.Clone(existing)
	if out == nil {
		out = map[string]string{}
	}

	for k, v := range patch {
		out[k] = v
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
