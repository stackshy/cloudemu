package nosql

import (
	"context"
	"sort"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// CreateOCIIndex builds a secondary index from OCI's key list.
//
//cloudemu:operation workrequest
func (m *Mock) CreateOCIIndex(
	_ context.Context, compartmentID, nameOrID string, spec driver.OCIIndexSpec, ifNotExists bool,
) (*driver.OCIIndex, error) {
	if spec.JSONKeys {
		return nil, cerrors.New(cerrors.InvalidArgument,
			"JSON-path index keys (jsonPath, jsonFieldType) are not supported; CloudEmu indexes declared columns")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	t, err := m.resolveIn(compartmentID, nameOrID)
	if err != nil {
		return nil, err
	}

	if existing, findErr := findIndex(t, spec.Name); findErr == nil {
		if ifNotExists {
			return existing.Clone(), nil
		}

		return nil, cerrors.Newf(cerrors.AlreadyExists, "index %q already exists on table %q", spec.Name, t.Name)
	}

	idx, err := m.createIndex(t, spec)
	if err != nil {
		return nil, err
	}

	return idx.Clone(), nil
}

// GetOCIIndex returns one index on a table.
func (m *Mock) GetOCIIndex(_ context.Context, compartmentID, nameOrID, indexName string) (*driver.OCIIndex, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	t, err := m.resolveIn(compartmentID, nameOrID)
	if err != nil {
		return nil, err
	}

	idx, err := findIndex(t, indexName)
	if err != nil {
		return nil, err
	}

	return idx.Clone(), nil
}

// ListOCIIndexes returns a table's indexes ordered by name. A non-empty
// indexName is a shell-glob pattern that narrows the listing, as OCI's name
// query parameter does.
func (m *Mock) ListOCIIndexes(_ context.Context, compartmentID, nameOrID, indexName string) ([]driver.OCIIndex, error) {
	matches, err := nameMatcher(indexName)
	if err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	t, err := m.resolveIn(compartmentID, nameOrID)
	if err != nil {
		return nil, err
	}

	out := make([]driver.OCIIndex, 0, len(t.Indexes))

	for _, idx := range t.Indexes {
		if !matches(idx.Name) {
			continue
		}

		out = append(out, *idx.Clone())
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// DeleteOCIIndex drops an index. isIfExists makes dropping a missing index a
// no-op, as OCI's query parameter of that name does.
//
//cloudemu:operation workrequest
func (m *Mock) DeleteOCIIndex(_ context.Context, compartmentID, nameOrID, indexName string, ifExists bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, err := m.resolveIn(compartmentID, nameOrID)
	if err != nil {
		return err
	}

	if err := m.dropIndex(t, indexName); err != nil {
		if ifExists && cerrors.GetCode(err) == cerrors.NotFound {
			return nil
		}

		return err
	}

	return nil
}
