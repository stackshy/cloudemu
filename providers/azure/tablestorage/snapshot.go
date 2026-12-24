package tablestorage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	driver "github.com/stackshy/cloudemu/v2/services/tablestorage/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// tableSnapshot is the serialized state of the Table Storage mock: every table
// keyed by name, each with its entities keyed by their internal store key.
type tableSnapshot struct {
	Tables map[string]map[string]entitySnapshot `json:"tables,omitempty"`
}

// entitySnapshot mirrors storedEntity, keeping the system properties so ETags
// held by a client stay valid across a restore.
type entitySnapshot struct {
	Props     driver.Entity `json:"props"`
	Timestamp time.Time     `json:"timestamp"`
	ETag      string        `json:"etag"`
}

// Snapshot captures every table and its entities as JSON. includeAssets is
// unused: entities are the resource, so they are always captured.
func (m *Mock) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	snap := tableSnapshot{Tables: make(map[string]map[string]entitySnapshot, len(m.tables))}

	for name, td := range m.tables {
		snap.Tables[name] = td.snapshot()
	}

	return json.Marshal(snap)
}

func (td *tableData) snapshot() map[string]entitySnapshot {
	td.mu.RLock()
	defer td.mu.RUnlock()

	out := make(map[string]entitySnapshot, len(td.entities))

	for key, se := range td.entities {
		// Cloned because the result is marshaled after td.mu is released.
		c := se.clone()
		out[key] = entitySnapshot{Props: c.props, Timestamp: c.timestamp, ETag: c.etag}
	}

	return out
}

// Restore rebuilds every table under its original name with its entities,
// timestamps and ETags.
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	var snap tableSnapshot

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber() // keeps Edm.Int64 values exact

	if err := dec.Decode(&snap); err != nil {
		return fmt.Errorf("tablestorage: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for name, entities := range snap.Tables {
		td := &tableData{entities: make(map[string]*storedEntity, len(entities))}

		for key, es := range entities {
			if err := retypeNumbers(es.Props); err != nil {
				return fmt.Errorf("tablestorage: restore table %q: %w", name, err)
			}

			td.entities[key] = &storedEntity{props: es.Props, timestamp: es.Timestamp, etag: es.ETag}
			m.advanceTimestamp(es.Timestamp)
		}

		m.tables[name] = td
	}

	return nil
}

// retypeNumbers turns decoded json.Number values back into the types the store
// holds: int64 for Edm.Int64 properties, float64 for every other number.
func retypeNumbers(e driver.Entity) error {
	for k, v := range e {
		n, ok := v.(json.Number)
		if !ok {
			continue
		}

		var (
			typed any
			err   error
		)

		if edmType, _ := e[k+odataTypeSuffix].(string); edmType == edmInt64 {
			typed, err = n.Int64()
		} else {
			typed, err = n.Float64()
		}

		if err != nil {
			return fmt.Errorf("property %q: %w", k, err)
		}

		e[k] = typed
	}

	return nil
}

// advanceTimestamp keeps later mutations newer than every restored entity.
func (m *Mock) advanceTimestamp(ts time.Time) {
	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	if ts.After(m.lastTS) {
		m.lastTS = ts
	}
}
