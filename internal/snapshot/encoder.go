package snapshot

import (
	"context"
	"encoding/json"
	"errors"
)

var (
	errStateTwice = errors.New("snapshot encode: State called twice")
	errNoState    = errors.New("snapshot encode: State not called")
)

// Encoder collects what one Frozen writes.
type Encoder struct {
	state json.RawMessage
}

// State marshals v as the service's state.
func (e *Encoder) State(v any) error {
	if e.state != nil {
		return errStateTwice
	}

	raw, err := marshal(v)
	if err != nil {
		return err
	}

	e.state = raw

	return nil
}

// Encode runs f and returns the segment it wrote.
func Encode(ctx context.Context, f Frozen) (Segment, error) {
	var e Encoder
	if err := f.Encode(ctx, &e); err != nil {
		return Segment{}, err
	}

	if e.state == nil {
		return Segment{}, errNoState
	}

	return Segment{State: e.state}, nil
}

// marshal encodes v. A RawMessage is JSON already, so it is not encoded again.
func marshal(v any) (json.RawMessage, error) {
	if raw, ok := v.(json.RawMessage); ok && len(raw) > 0 {
		return raw, nil
	}

	return json.Marshal(v)
}
