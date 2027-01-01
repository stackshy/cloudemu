package dynamodb

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/itemindex"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// dynamoSnapshot is the full serialized state of the DynamoDB mock: every table
// keyed by name, each with its config (including secondary indexes), items,
// TTL/stream configuration, stream records, sequence counter, tags, and PITR
// flag. Items are keyed by their internal store key so they restore under the
// same identity.
type dynamoSnapshot struct {
	Tables       map[string]*tableSnapshot          `json:"tables,omitempty"`
	Backups      map[string]*backupSnapshot         `json:"backups,omitempty"`
	GlobalTables map[string]*driver.GlobalTableInfo `json:"globalTables,omitempty"`
	// TransactTokens are the ClientRequestTokens still remembered.
	TransactTokens map[string]transactTokenSnapshot `json:"transactTokens,omitempty"`
}

// transactTokenSnapshot is one remembered ClientRequestToken's serialized
// state.
type transactTokenSnapshot struct {
	Fingerprint string    `json:"fingerprint"`
	StoredAt    time.Time `json:"storedAt"`
}

// backupSnapshot is one on-demand backup's serialized state: its description
// (including the source-table schema) and the item set captured at backup time.
type backupSnapshot struct {
	Info  driver.BackupInfo `json:"info"`
	Items []map[string]any  `json:"items,omitempty"`
}

type tableSnapshot struct {
	Config        driver.TableConfig                   `json:"config"`
	Items         map[string]item                      `json:"items,omitempty"`
	TTLConfig     driver.TTLConfig                     `json:"ttlConfig,omitempty"`
	StreamConfig  driver.StreamConfig                  `json:"streamConfig,omitempty"`
	StreamRecords []driver.StreamRecord                `json:"streamRecords,omitempty"`
	SeqCounter    int64                                `json:"seqCounter,omitempty"`
	Tags          map[string]string                    `json:"tags,omitempty"`
	PITREnabled   bool                                 `json:"pitrEnabled,omitempty"`
	KinesisDests  map[string]driver.KinesisDestination `json:"kinesisDests,omitempty"`
	CI            map[string]ciSnapshot                `json:"contributorInsights,omitempty"`
}

// ciSnapshot is one table/index Contributor Insights record's serialized state.
type ciSnapshot struct {
	Status         string  `json:"status"`
	LastUpdateUnix float64 `json:"lastUpdateUnix,omitempty"`
}

// Snapshot captures every table's full state as JSON. IncludeBodies is unused.
// DynamoDB items are the resource, so they are always captured.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	f := frozenState{items: make(map[string]memstore.View[item], len(m.tables))}
	snap := &f.dynamoSnapshot
	snap.Tables = make(map[string]*tableSnapshot, len(m.tables))

	for name, td := range m.tables {
		// Writers edit the table's fields in place, and replace items and stream
		// records whole.
		cfg, _ := memstore.CloneTree(td.config).(driver.TableConfig)

		snap.Tables[name] = &tableSnapshot{
			Config:        cfg,
			TTLConfig:     td.ttlConfig,
			StreamConfig:  td.streamConfig,
			StreamRecords: slices.Clip(td.streamRecords),
			SeqCounter:    td.seqCounter.Load(),
			Tags:          maps.Clone(td.tags),
			PITREnabled:   td.pitrEnabled,
			KinesisDests:  maps.Clone(td.kinesisDests),
			CI:            ciToSnapshot(td.ci),
		}
		f.items[name] = td.items.View()
	}

	if len(m.txIdempotency) > 0 {
		snap.TransactTokens = make(map[string]transactTokenSnapshot, len(m.txIdempotency))
		for token, rec := range m.txIdempotency {
			snap.TransactTokens[token] = transactTokenSnapshot{Fingerprint: rec.fingerprint, StoredAt: rec.storedAt}
		}
	}

	if len(m.globalTables) > 0 {
		snap.GlobalTables = make(map[string]*driver.GlobalTableInfo, len(m.globalTables))

		for name, info := range m.globalTables {
			cp := copyGlobalTable(info)
			snap.GlobalTables[name] = &cp
		}
	}

	if len(m.backups) > 0 {
		snap.Backups = make(map[string]*backupSnapshot, len(m.backups))
		for arn, b := range m.backups {
			snap.Backups[arn] = &backupSnapshot{Info: b.info, Items: b.items}
		}
	}

	return &f, nil
}

// convertItems returns a copy of items with convert applied to each.
func convertItems(items []map[string]any, convert func(map[string]any) map[string]any) []map[string]any {
	out := make([]map[string]any, len(items))
	for i := range items {
		out[i] = convert(items[i])
	}

	return out
}

// convertRecords returns a copy of records with convert applied to the key and
// the images of each.
func convertRecords(records []driver.StreamRecord, convert func(map[string]any) map[string]any) []driver.StreamRecord {
	out := slices.Clone(records)
	for i := range out {
		out[i].Keys = convert(out[i].Keys)
		out[i].NewImage = convert(out[i].NewImage)
		out[i].OldImage = convert(out[i].OldImage)
	}

	return out
}

// frozenState is the state at the moment of a Snapshot, with the items of the
// tables apart: they go into the tables when it is encoded.
type frozenState struct {
	dynamoSnapshot
	items map[string]memstore.View[item]
}

func (f *frozenState) Encode(ctx context.Context, e *snapshot.Encoder) error {
	snap := f.dynamoSnapshot
	snap.Tables = make(map[string]*tableSnapshot, len(f.Tables))

	for name, frozen := range f.Tables {
		table := *frozen
		table.Items = make(map[string]item, f.items[name].Len())

		for key, it := range f.items[name].All() {
			table.Items[key] = expr.TagItem(it)
		}

		table.StreamRecords = convertRecords(table.StreamRecords, expr.TagItem)
		snap.Tables[name] = &table
	}

	snap.Backups = make(map[string]*backupSnapshot, len(f.Backups))
	for arn, b := range f.Backups {
		snap.Backups[arn] = &backupSnapshot{Info: b.Info, Items: convertItems(b.Items, expr.TagItem)}
	}

	return snapshot.Value(snap).Encode(ctx, e)
}

// Restore rebuilds every table under its original name and item keys, retyping
// the numbers, binaries and sets of items and stream records, so they survive
// the round-trip.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap dynamoSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("dynamodb: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for name, ts := range snap.Tables {
		td := &tableData{
			config:        ts.Config,
			items:         itemindex.NewItems[item](itemindex.Views(&ts.Config)),
			ttlConfig:     ts.TTLConfig,
			streamConfig:  ts.StreamConfig,
			streamRecords: convertRecords(ts.StreamRecords, expr.RetypeItem),
			tags:          ts.Tags,
			pitrEnabled:   ts.PITREnabled,
			kinesisDests:  ts.KinesisDests,
			ci:            ciFromSnapshot(ts.CI),
		}
		td.seqCounter.Store(ts.SeqCounter)

		for key, item := range ts.Items {
			td.items.Set(key, expr.RetypeItem(item))
		}

		m.tables[name] = td
	}

	for arn, bs := range snap.Backups {
		m.backups[arn] = &backupData{info: bs.Info, items: convertItems(bs.Items, expr.RetypeItem)}
	}

	for token, rec := range snap.TransactTokens {
		m.txIdempotency[token] = txIdempotencyRecord{fingerprint: rec.Fingerprint, storedAt: rec.StoredAt}
	}

	for name, info := range snap.GlobalTables {
		cp := copyGlobalTable(info)
		m.globalTables[name] = &cp
	}

	return nil
}

// ciToSnapshot converts a table's in-memory Contributor Insights records to
// their serialized form.
func ciToSnapshot(ci map[string]ciRecord) map[string]ciSnapshot {
	if len(ci) == 0 {
		return nil
	}

	out := make(map[string]ciSnapshot, len(ci))
	for index, rec := range ci {
		out[index] = ciSnapshot{Status: rec.status, LastUpdateUnix: rec.lastUpdateUnix}
	}

	return out
}

// ciFromSnapshot rebuilds a table's Contributor Insights records from their
// serialized form.
func ciFromSnapshot(snap map[string]ciSnapshot) map[string]ciRecord {
	if len(snap) == 0 {
		return nil
	}

	out := make(map[string]ciRecord, len(snap))
	for index, s := range snap {
		out[index] = ciRecord{status: s.Status, lastUpdateUnix: s.LastUpdateUnix}
	}

	return out
}
