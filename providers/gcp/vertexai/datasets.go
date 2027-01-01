package vertexai

import (
	"context"
	"maps"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/vertexai/driver"
)

// locationOf extracts the location segment from a resource name, or the
// default when absent.
func locationOf(name string) string {
	parts := strings.Split(name, "/")
	for i, p := range parts {
		if p == "locations" && i+1 < len(parts) {
			return parts[i+1]
		}
	}

	return defaultLocation
}

// projectOf extracts the project segment from a projects/{p}/... resource
// name, or "" when absent.
func projectOf(name string) string {
	rest, ok := strings.CutPrefix(name, "projects/")
	if !ok {
		return ""
	}

	project, _, _ := strings.Cut(rest, "/")

	return project
}

func (m *Mock) CreateDataset(ctx context.Context, cfg driver.DatasetConfig) (*driver.Operation, *driver.Dataset, error) {
	now := m.now()
	name := m.resName(cfg.Location, "datasets", m.newID())
	ds := &driver.Dataset{
		Name:              name,
		DisplayName:       cfg.DisplayName,
		MetadataSchemaURI: cfg.MetadataSchemaURI,
		Labels:            maps.Clone(cfg.Labels),
		CreateTime:        now,
		UpdateTime:        now,
	}
	m.datasets.Set(name, ds)
	m.emitMetric(ctx, "dataset/count", 1, map[string]string{dimLocation: orLocation(cfg.Location)})

	return m.doneOp(cfg.Location, name, "CreateDataset", ds), ds.Clone(), nil
}

func (m *Mock) GetDataset(_ context.Context, name string) (*driver.Dataset, error) {
	ds, ok := m.datasets.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "dataset %q not found", name)
	}

	return ds.Clone(), nil
}

func (m *Mock) ListDatasets(_ context.Context, location string) ([]driver.Dataset, error) {
	out := make([]driver.Dataset, 0)

	for _, ds := range m.datasets.All() {
		if location == "" || locationOf(ds.Name) == location {
			out = append(out, *ds.Clone())
		}
	}

	return out, nil
}

func (m *Mock) PatchDataset(_ context.Context, name string, upd driver.DatasetUpdate) (*driver.Dataset, error) {
	var out *driver.Dataset

	// Only fields the update mask named are touched.
	found, _ := m.datasets.Mutate(name, func(p **driver.Dataset) error {
		ds := *p

		if upd.DisplayName != nil {
			ds.DisplayName = *upd.DisplayName
		}

		if upd.SetLabels {
			ds.Labels = maps.Clone(upd.Labels)
		}

		ds.UpdateTime = m.now()
		out = ds.Clone()

		return nil
	})
	if !found {
		return nil, errors.Newf(errors.NotFound, "dataset %q not found", name)
	}

	return out, nil
}

func (m *Mock) DeleteDataset(_ context.Context, name string) (*driver.Operation, error) {
	if !m.datasets.Has(name) {
		return nil, errors.Newf(errors.NotFound, "dataset %q not found", name)
	}

	m.datasets.Delete(name)

	return m.doneOp(locationOf(name), name, "DeleteDataset", nil), nil
}

func (m *Mock) ImportData(_ context.Context, name, _ string) (*driver.Operation, error) {
	if !m.datasets.Has(name) {
		return nil, errors.Newf(errors.NotFound, "dataset %q not found", name)
	}

	return m.doneOp(locationOf(name), name, "ImportData", nil), nil
}

func (m *Mock) ExportData(_ context.Context, name, _ string) (*driver.Operation, error) {
	if !m.datasets.Has(name) {
		return nil, errors.Newf(errors.NotFound, "dataset %q not found", name)
	}

	return m.doneOp(locationOf(name), name, "ExportData", nil), nil
}
