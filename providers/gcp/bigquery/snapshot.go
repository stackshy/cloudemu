package bigquery

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/bigquery/driver"
)

var _ snapshot.Versioned = (*Mock)(nil)

// bqSnapshot is the full serialized state of the BigQuery mock: every dataset
// keyed by "{project}\x00{datasetId}", each with its metadata and tables, so
// identifiers (etag, ids, timestamps) restore unchanged.
type bqSnapshot struct {
	Datasets map[string]*datasetSnapshot `json:"datasets,omitempty"`
}

type datasetSnapshot struct {
	Info   driver.Dataset           `json:"info"`
	Tables map[string]*driver.Table `json:"tables,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every dataset and its tables as JSON.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	snap := bqSnapshot{Datasets: make(map[string]*datasetSnapshot)}

	for key, entry := range m.datasets.All() {
		snap.Datasets[key] = &datasetSnapshot{Info: entry.info, Tables: entry.tables.All()}
	}

	return snapshot.Encoded(snap)
}

// Restore rebuilds every dataset under its original key with its tables intact.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap bqSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("bigquery: parse snapshot: %w", err)
	}

	for key, ds := range snap.Datasets {
		normalizeAccessRoles(ds.Info.Access) // Older snapshots can contain IAM role IDs.

		tables := memstore.New[*driver.Table](memstore.WithCounter(m.writes))
		for id, tbl := range ds.Tables {
			tables.Set(id, tbl)
		}

		m.datasets.Set(key, &datasetEntry{info: ds.Info, tables: tables})
	}

	return nil
}
