package snapshot

import (
	"bytes"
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
	stored  []memstore.StoredRef
}

// State marshals v as the service's state.
func (e *Encoder) State(v any) error {
	raw, err := marshal(v)
	if err != nil {
		return err
	}

	return e.Compact(raw)
}

// Compact is State for JSON without white space between its tokens, as
// json.Marshal writes it. It is neither copied nor checked.
func (e *Encoder) Compact(state json.RawMessage) error {
	if e.state != nil {
		return errStateTwice
	}

	e.state = state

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

// Encode runs f and returns the segment it wrote, whose State has no white
// space between its tokens. The bodies of the segment go to bodies, which every service of a snapshot shares.
func Encode(ctx context.Context, f Frozen, bodies BodyTable) (Segment, error) {
	e := Encoder{bodies: bodies}
	if err := f.Encode(ctx, &e); err != nil {
		return Segment{}, err
	}

	if e.state == nil {
		return Segment{}, errNoState
	}

	slices.Sort(e.digests)

	return Segment{State: e.state, Bodies: bodies, Digests: slices.Compact(e.digests), Stored: e.stored}, nil
}

// marshal encodes v without white space between the tokens. A RawMessage is
// JSON already, so it only loses that.
func marshal(v any) (json.RawMessage, error) {
	raw, ok := v.(json.RawMessage)
	if !ok || len(raw) == 0 {
		return json.Marshal(v)
	}

	var out bytes.Buffer

	out.Grow(len(raw))

	if err := json.Compact(&out, raw); err != nil {
		return nil, err
	}

	return out.Bytes(), nil
}
