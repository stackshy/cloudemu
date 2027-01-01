package operations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// registrySnapshot is the saved state: the records in creation order, the last
// sequence number handed out (which may belong to a deleted record), and any
// active settle deadlines for in-flight operations.
type registrySnapshot struct {
	Operations []json.RawMessage    `json:"operations,omitempty"` // each an opdriver.Operation
	Seq        uint64               `json:"seq,omitempty"`
	Pending    map[string]time.Time `json:"pending,omitempty"`
}

// keyOperations is the name of registrySnapshot.Operations.
const keyOperations = "operations"

// Snapshot captures every record.
func (m *Mock) Snapshot(context.Context, snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	records := m.under(func(string) bool { return true })
	now := m.clock.Now()

	var pending map[string]time.Time

	for _, r := range records {
		if now.Before(r.pendingUntil) {
			if pending == nil {
				pending = map[string]time.Time{}
			}

			pending[r.op.Name] = r.pendingUntil
		}
	}

	return frozen{records: records, seq: m.seq, pending: pending}, nil
}

// frozen is the registry at the moment of a Snapshot.
type frozen struct {
	records []*entry
	seq     uint64
	pending map[string]time.Time
}

// Encode writes a registrySnapshot. The records are in JSON already, and
// json.Marshal would go through all of it again.
func (f frozen) Encode(_ context.Context, e *snapshot.Encoder) error {
	rest, err := json.Marshal(registrySnapshot{Seq: f.seq, Pending: f.pending})
	if err != nil || len(f.records) == 0 {
		return errors.Join(err, e.Compact(rest))
	}

	comma := []byte(",")
	parts := [][]byte{[]byte(`{"` + keyOperations + `":[`), f.records[0].saved}

	for _, r := range f.records[1:] {
		parts = append(parts, comma, r.saved)
	}

	parts = append(parts, []byte("]"))
	if f.seq > 0 || len(f.pending) > 0 {
		parts = append(parts, comma)
	}

	return e.Compact(bytes.Join(append(parts, rest[1:]), nil))
}

// Restore loads the records in their saved order. A registry with lower caps
// than the saved one keeps the newest records.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	records, seq, pending, err := savedRecords(seg.State)
	if err != nil {
		return fmt.Errorf("operations: parse snapshot: %w", err)
	}

	now := m.clock.Now()

	m.mu.Lock()
	defer m.mu.Unlock()

	m.records.Clear()
	clear(m.parents)

	for _, r := range records {
		if until, ok := pending[r.op.Name]; ok && now.Before(until) {
			r.pendingUntil = until
		}

		m.add(r)
	}

	m.seq = seq

	return nil
}

// savedRecords reads a registrySnapshot. A record keeps its JSON, so the next
// snapshot does not encode it again.
func savedRecords(state json.RawMessage) (records []*entry, seq uint64, pending map[string]time.Time, err error) {
	in := snapshot.NewJSONReader(bytes.NewReader(state))

	var scratch []byte

	next := func() (failed error) {
		if scratch, failed = in.Raw(scratch[:0]); failed != nil {
			return failed
		}

		r := &entry{saved: bytes.Clone(scratch)}
		records = append(records, r)

		return json.Unmarshal(r.saved, &r.op)
	}

	err = in.Object(func(name string) error {
		switch name {
		case keyOperations:
			return in.Array(next)
		case "seq":
			return in.Value(&seq)
		case "pending":
			return in.Value(&pending)
		default:
			return in.Value(new(json.RawMessage))
		}
	})

	return records, seq, pending, err
}
