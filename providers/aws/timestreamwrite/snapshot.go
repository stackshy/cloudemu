package timestreamwrite

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/timestreamwrite/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// timestreamSnapshot is the full serialized state of the Timestream Write mock.
// The stores hold exported driver types, so they serialize directly, keyed by
// database name and table "databaseName/tableName". The wired opts are not
// serialized.
type timestreamSnapshot struct {
	Databases map[string]driver.Database `json:"databases,omitempty"`
	Tables    map[string]driver.Table    `json:"tables,omitempty"`

	// Records holds the ingested records per table key, keyed by record identity.
	Records map[string]map[string]StoredRecord `json:"records,omitempty"`
	// BatchLoadTasks holds the batch load tasks by task id; ClientTokens maps
	// each idempotency token to its task id.
	BatchLoadTasks map[string]storedTask `json:"batchLoadTasks,omitempty"`
	ClientTokens   map[string]string     `json:"clientTokens,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused. Timestream Write is
// control-plane only and holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	snap := timestreamSnapshot{}

	if m.databases.Len() > 0 {
		snap.Databases = m.databases.All()
	}

	if m.tables.Len() > 0 {
		snap.Tables = m.tables.All()
	}

	m.mu.Lock()

	if len(m.records) > 0 {
		snap.Records = cloneRecords(m.records)
	}

	if len(m.tasks) > 0 {
		snap.BatchLoadTasks = make(map[string]storedTask, len(m.tasks))
		for id, t := range m.tasks {
			snap.BatchLoadTasks[id] = *t
		}
	}

	if len(m.clientTokens) > 0 {
		snap.ClientTokens = maps.Clone(m.clientTokens)
	}

	b, err := snapshot.Encoded(snap)
	m.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("timestreamwrite: snapshot: %w", err)
	}

	return b, nil
}

// Restore rebuilds the mock's state under the original identities: every
// database name (and the arn derived from it) and every table key is preserved,
// so a restore is transparent to clients.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap timestreamSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("timestreamwrite: parse snapshot: %w", err)
	}

	for name := range snap.Databases {
		m.databases.Set(name, snap.Databases[name])
	}

	for key := range snap.Tables {
		m.tables.Set(key, snap.Tables[key])
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for key, recs := range snap.Records {
		m.records[key] = maps.Clone(recs)
	}

	for id := range snap.BatchLoadTasks {
		t := snap.BatchLoadTasks[id]
		m.tasks[id] = &t
	}

	maps.Copy(m.clientTokens, snap.ClientTokens)

	return nil
}

func cloneRecords(in map[string]map[string]StoredRecord) map[string]map[string]StoredRecord {
	out := make(map[string]map[string]StoredRecord, len(in))
	for k, v := range in {
		out[k] = maps.Clone(v)
	}

	return out
}
