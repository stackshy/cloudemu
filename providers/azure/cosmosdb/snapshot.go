package cosmosdb

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/itemindex"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// cosmosSnapshot is the full serialized state of the Cosmos DB mock: every
// container keyed by name (with its config, items, TTL/change-feed
// configuration, feed records, sequence counter, and tags), plus the
// Cosmos-account cost attributes seeded for the TableAttributes discovery
// capability, and the Meta store (databases, offers, container settings, RBAC,
// scripts). Items are keyed by their internal store key so they restore under
// the same identity.
type cosmosSnapshot struct {
	Tables       map[string]*tableSnapshot           `json:"tables,omitempty"`
	AccountAttrs map[string]driver.AccountAttributes `json:"accountAttrs,omitempty"`
	Meta         *metaSnapshot                       `json:"meta,omitempty"`
}

type tableSnapshot struct {
	Config        driver.TableConfig        `json:"config"`
	Items         map[string]map[string]any `json:"items,omitempty"`
	TTLConfig     driver.TTLConfig          `json:"ttlConfig,omitempty"`
	StreamConfig  driver.StreamConfig       `json:"streamConfig,omitempty"`
	StreamRecords []driver.StreamRecord     `json:"streamRecords,omitempty"`
	SeqCounter    int64                     `json:"seqCounter,omitempty"`
	Tags          map[string]string         `json:"tags,omitempty"`
}

// Snapshot captures every container's full state as JSON. IncludeBodies is
// unused: Cosmos items are the resource, so they are always captured.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	snap := cosmosSnapshot{Tables: make(map[string]*tableSnapshot, len(m.tables)), Meta: m.meta.snapshot()}

	for name, td := range m.tables {
		snap.Tables[name] = td.snapshot()
	}

	if len(m.accountAttrs) > 0 {
		snap.AccountAttrs = make(map[string]driver.AccountAttributes, len(m.accountAttrs))
		maps.Copy(snap.AccountAttrs, m.accountAttrs)
	}

	return snapshot.Value(snap), nil
}

// snapshot copies the container between two writes. The caller holds Mock.mu.
func (td *tableData) snapshot() *tableSnapshot {
	td.mu.RLock()
	defer td.mu.RUnlock()

	// Writers edit the table's fields in place, and replace items and stream
	// records whole.
	cfg, _ := memstore.CloneTree(td.config).(driver.TableConfig)

	return &tableSnapshot{
		Config:        cfg,
		Items:         td.items.All(),
		TTLConfig:     td.ttlConfig,
		StreamConfig:  td.streamConfig,
		StreamRecords: slices.Clip(td.streamRecords),
		SeqCounter:    td.seqCounter.Load(),
		Tags:          maps.Clone(td.tags),
	}
}

// Restore rebuilds every container under its original name and item keys,
// retyping item numbers back into expr.Number so exact decimals survive the
// round-trip.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap cosmosSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("cosmosdb: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for name, ts := range snap.Tables {
		td := &tableData{
			config:        ts.Config,
			items:         itemindex.NewItems[map[string]any](itemindex.Views(&ts.Config)),
			ttlConfig:     ts.TTLConfig,
			streamConfig:  ts.StreamConfig,
			streamRecords: ts.StreamRecords,
			tags:          ts.Tags,
		}
		td.seqCounter.Store(ts.SeqCounter)

		for key, item := range ts.Items {
			td.items.Set(key, expr.RetypeItem(item))
		}

		m.tables[name] = td
	}

	if len(snap.AccountAttrs) > 0 {
		if m.accountAttrs == nil {
			m.accountAttrs = make(map[string]driver.AccountAttributes, len(snap.AccountAttrs))
		}

		maps.Copy(m.accountAttrs, snap.AccountAttrs)
	}

	if snap.Meta != nil {
		m.meta.restore(snap.Meta)
	}

	return nil
}
