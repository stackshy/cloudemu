package snapshot

import (
	"context"
	"encoding/json"
)

// Frozen is a service's state at the moment of its Snapshot. It can be encoded
// after writers resume, and more than once.
type Frozen interface {
	// Encode writes the state to e, calling e.State or e.Compact exactly once.
	Encode(ctx context.Context, e *Encoder) error
}

// Encoded marshals v now and returns a Frozen that replays the bytes.
func Encoded(v any) (Frozen, error) {
	raw, err := marshal(v)
	if err != nil {
		return nil, err
	}

	return encoded(raw), nil
}

// Value returns a Frozen that marshals v when it is encoded, so writers do not
// wait for that. v holds only what no writer changes: memstore.Freeze views,
// copies made under the service's lock and values that writers replace whole.
func Value(v any) Frozen { return value{v: v} }

type value struct{ v any }

func (f value) Encode(_ context.Context, e *Encoder) error { return e.State(f.v) }

type encoded json.RawMessage

func (f encoded) Encode(_ context.Context, e *Encoder) error {
	return e.Compact(json.RawMessage(f))
}
