package operations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// registrySnapshot is the saved state: the records in creation order, and the
// last sequence number handed out, which may belong to a deleted record.
type registrySnapshot struct {
	Operations []json.RawMessage `json:"operations,omitempty"` // each an opdriver.Operation
	Seq        uint64            `json:"seq,omitempty"`
}

// keyOperations is the name of registrySnapshot.Operations.
const keyOperations = "operations"

// MarshalJSON saves the terminal result even during a simulated delay.
// Restoring the operation finishes the wait along with its target resource.
func (r *entry) MarshalJSON() ([]byte, error) {
	op := r.op
	if !r.pendingUntil.IsZero() {
		op.Done = true
	}

	return json.Marshal(&op)
}

// Snapshot captures every record.
func (m *Mock) Snapshot(context.Context, snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return frozen{records: m.under(func(string) bool { return true }), seq: m.seq}, nil
}

// frozen is the registry at the moment of a Snapshot.
type frozen struct {
	records []*entry
	seq     uint64
}

// Encode writes a registrySnapshot. The records are in JSON already, and
// json.Marshal would go through all of it again.
func (f frozen) Encode(_ context.Context, e *snapshot.Encoder) error {
	rest, err := json.Marshal(registrySnapshot{Seq: f.seq})
	if err != nil || len(f.records) == 0 {
		return errors.Join(err, e.Compact(rest))
	}

	comma := []byte(",")
	parts := [][]byte{[]byte(`{"` + keyOperations + `":[`), f.records[0].saved}

	for _, r := range f.records[1:] {
		parts = append(parts, comma, r.saved)
	}

	parts = append(parts, []byte("]"))
	if f.seq > 0 {
		parts = append(parts, comma)
	}

	return e.Compact(bytes.Join(append(parts, rest[1:]), nil))
}

// Restore loads the records in their saved order. A registry with lower caps
// than the saved one keeps the newest records.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	records, seq, err := savedRecords(seg.State)
	if err != nil {
		return fmt.Errorf("operations: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.records.Clear()
	clear(m.parents)

	for _, r := range records {
		m.add(r)
	}

	m.seq = seq

	return nil
}

// savedRecords reads a registrySnapshot. A record keeps its JSON, so the next
// snapshot does not encode it again.
func savedRecords(state json.RawMessage) (records []*entry, seq uint64, err error) {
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
		default:
			return in.Value(new(json.RawMessage))
		}
	})

	return records, seq, err
}
