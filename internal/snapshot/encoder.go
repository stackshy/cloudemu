package snapshot

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

var (
	errStateTwice = errors.New("snapshot encode: State called twice")
	errNoState    = errors.New("snapshot encode: State not called")
)

// Encoder collects what one Frozen writes.
type Encoder struct {
	state   json.RawMessage
	bodies  BodyTable
	digests []string // of every chunk of Body, in any order and with doubles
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

// Body puts b's chunks in the snapshot's body table, unless they are there
// already.
func (e *Encoder) Body(b memstore.Body) {
	for _, c := range b.Chunks() {
		e.digests = append(e.digests, c.Digest())

		if _, ok := e.bodies[c.Digest()]; !ok {
			e.bodies[c.Digest()] = c
		}
	}
}

// Encode runs f and returns the segment it wrote. The bodies of the segment go
// to bodies, which every service of a snapshot shares.
func Encode(ctx context.Context, f Frozen, bodies BodyTable) (Segment, error) {
	e := Encoder{bodies: bodies}
	if err := f.Encode(ctx, &e); err != nil {
		return Segment{}, err
	}

	if e.state == nil {
		return Segment{}, errNoState
	}

	slices.Sort(e.digests)

	return Segment{State: e.state, Bodies: bodies, Digests: slices.Compact(e.digests)}, nil
}

// marshal encodes v. A RawMessage is JSON already, so it is not encoded again.
func marshal(v any) (json.RawMessage, error) {
	if raw, ok := v.(json.RawMessage); ok && len(raw) > 0 {
		return raw, nil
	}

	return json.Marshal(v)
}
