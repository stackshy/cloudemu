package resourceexplorer2

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

func (m *Mock) newIndex() *driver.Index {
	return &driver.Index{
		ARN:    idgen.AWSARN(arnService, m.region, m.accountID, "index/"+idgen.UUID()),
		Region: m.region, Type: driver.IndexTypeLocal, CreatedAt: m.clock.Now().UTC(),
	}
}

// ListIndexes returns a copy of every index.
func (m *Mock) ListIndexes(_ context.Context) ([]driver.Index, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]driver.Index, 0, len(m.indexes))
	for _, r := range slices.Sorted(maps.Keys(m.indexes)) {
		out = append(out, m.indexes[r].Clone())
	}

	return out, nil
}

// GetIndex returns the index of the region.
func (m *Mock) GetIndex(_ context.Context) (*driver.Index, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	idx, ok := m.indexes[m.region]
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "no index in region: %s", m.region)
	}

	return clonePtr(*idx), nil
}

// CreateIndex returns the region's index, making it when it is missing, and
// sets its tags when given.
func (m *Mock) CreateIndex(_ context.Context, tags map[string]string) (*driver.Index, error) {
	if err := validateTags(tags); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	idx, ok := m.indexes[m.region]
	if !ok {
		idx = m.newIndex()
		m.indexes[m.region] = idx
	}

	if len(tags) > 0 {
		idx.Tags = copyTags(tags)
	}

	return clonePtr(*idx), nil
}

// DeleteIndex removes the index with the given ARN and, as in AWS, every view
// of its region. It returns the removed index and the time of the change.
func (m *Mock) DeleteIndex(_ context.Context, arn string) (*driver.Index, time.Time, error) {
	if err := checkARN("Arn", arn); err != nil {
		return nil, time.Time{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for region, idx := range m.indexes {
		if idx.ARN != arn {
			continue
		}

		delete(m.indexes, region)

		marker := ":" + region + ":"
		for viewARN := range m.views {
			if strings.Contains(viewARN, marker) {
				m.deleteViewLocked(viewARN)
			}
		}

		return clonePtr(*idx), m.clock.Now().UTC(), nil
	}

	return nil, time.Time{}, cerrors.Newf(cerrors.NotFound, "index not found: %s", arn)
}
