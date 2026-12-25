package snapshot

import (
	"context"
	"encoding/json"
)

// Frozen is a service's state at the moment of its Snapshot. It can be encoded
// after writers resume, and more than once.
type Frozen interface {
	// Encode writes the state to e, calling e.State exactly once.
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

type encoded json.RawMessage

func (f encoded) Encode(_ context.Context, e *Encoder) error {
	return e.State(json.RawMessage(f))
}
