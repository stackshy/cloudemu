package snapshot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

var (
	// ErrBodyOmitted means the snapshot was taken without object bodies, so it
	// knows the size of the body but not the bytes.
	ErrBodyOmitted = errors.New("body omitted from the snapshot")
	// ErrBodyMissing means the snapshot should hold the bytes of a body and
	// does not, or holds other bytes.
	ErrBodyMissing = errors.New("body missing from the snapshot")
)

// BodyRef stands for an object body in a service's state. The bytes are in the
// snapshot's BodyTable under the digests in Chunks. A ref with a size and no
// chunks is a body that was left out (Options.IncludeBodies is false), unless
// Engine says where the storage engine of the server keeps it.
type BodyRef struct {
	Size   int64               `json:"size"`
	Chunks []string            `json:"chunks,omitempty"`
	Engine *memstore.StoredRef `json:"engine,omitempty"`

	body memstore.Body // the body of a ref from Bodies.Ref; it gives Chunks
}

// MarshalJSON writes the size and the digests of the chunks.
func (r *BodyRef) MarshalJSON() ([]byte, error) {
	type plain BodyRef

	out := plain{Size: r.Size, Chunks: r.Chunks, Engine: r.Engine}
	for _, c := range r.body.Chunks() {
		out.Chunks = append(out.Chunks, c.Digest())
	}

	return json.Marshal(out)
}

// BodySource gives a restore the bytes behind the BodyRefs of a segment.
type BodySource interface {
	// Open returns the body ref names. It fails with ErrBodyOmitted for a body
	// that was left out and with ErrBodyMissing for one that is damaged.
	Open(ref BodyRef) (memstore.Body, error)
}

// BodyTable holds the body chunks of a snapshot by digest, each one once
// however many objects share it.
type BodyTable map[string]*memstore.Chunk

// Open implements BodySource.
func (t BodyTable) Open(ref BodyRef) (memstore.Body, error) {
	if ref.Engine != nil {
		return memstore.StoredBody(*ref.Engine, ref.Size), nil
	}

	if len(ref.Chunks) == 0 && ref.Size > 0 {
		return memstore.Body{}, ErrBodyOmitted
	}

	chunks := make([]*memstore.Chunk, 0, len(ref.Chunks))

	for _, digest := range ref.Chunks {
		c, ok := t[digest]
		if !ok || c == nil {
			return memstore.Body{}, fmt.Errorf("%w: no chunk %s", ErrBodyMissing, digest)
		}

		if c.Digest() != digest {
			return memstore.Body{}, fmt.Errorf("%w: chunk %s holds other bytes", ErrBodyMissing, digest)
		}

		chunks = append(chunks, c)
	}

	b := memstore.BodyFromChunks(chunks)
	if b.Len() != ref.Size {
		return memstore.Body{}, fmt.Errorf("%w: %d bytes, want %d", ErrBodyMissing, b.Len(), ref.Size)
	}

	return b, nil
}

// Bodies collects the object bodies of one Snapshot call. The service puts the
// ref it gets for each body in its state and returns Frozen(state). The refs
// are hashed when the state is encoded, so writers never wait for that.
type Bodies struct {
	Options
	held   []memstore.Body
	stored []*BodyRef // the refs of the bodies a storage engine holds
}

// Ref returns the ref of b. Without IncludeBodies it holds the size only and b
// is not kept, unless the destination has all of b already. A body in a
// storage engine stays there, so its place is always kept.
func (s *Bodies) Ref(b memstore.Body) *BodyRef {
	ref := &BodyRef{Size: b.Len()}

	if at, ok := b.Stored(); ok {
		ref.Engine = &at
		s.stored = append(s.stored, ref)

		return ref
	}

	if s.keeps(b) {
		ref.body = b
		s.held = append(s.held, b)
	}

	return ref
}

// Kept is Ref for a service that leaves a ref out of its state when the
// snapshot does not hold the bytes: it returns nil then.
func (s *Bodies) Kept(b memstore.Body) *BodyRef {
	if !s.keeps(b) {
		return nil
	}

	return s.Ref(b)
}

// keeps reports whether the snapshot holds b: it includes bodies, or the
// destination has every chunk already. It hashes nothing: a chunk that has no
// digest yet was never saved.
func (s *Bodies) keeps(b memstore.Body) bool {
	if _, ok := b.Stored(); ok {
		return true
	}

	if s.IncludeBodies || s.Saved == nil {
		return s.IncludeBodies
	}

	for _, c := range b.Chunks() {
		if digest, ok := c.Digested(); !ok || !s.Saved(digest) {
			return false
		}
	}

	return true
}

// Pieces returns a ref per piece of an upload in progress. Without
// IncludeBodies it returns nil: the upload is saved with no pieces, and its
// client sends them again.
func (s *Bodies) Pieces(pieces *memstore.Store[[]byte]) map[string]*BodyRef {
	return s.PiecesOf(pieces.All())
}

// PiecesOf is Pieces for a view of the store taken before.
func (s *Bodies) PiecesOf(pieces map[string][]byte) map[string]*BodyRef {
	if !s.IncludeBodies || len(pieces) == 0 {
		return nil
	}

	out := make(map[string]*BodyRef, len(pieces))
	for id, b := range pieces {
		out[id] = s.Ref(memstore.NewBody(b))
	}

	return out
}

// Frozen returns the state v, which holds refs from Ref, as a Frozen. v is
// encoded later: it must hold only copies and values that writers replace
// whole.
func (s *Bodies) Frozen(v any) Frozen {
	return frozenBodies{held: s.held, stored: s.stored, load: s.LoadStored, state: v}
}

type frozenBodies struct {
	held   []memstore.Body
	stored []*BodyRef
	load   func(context.Context, memstore.StoredRef) ([]byte, error)
	state  any
}

// Encode implements Frozen.
func (f frozenBodies) Encode(ctx context.Context, e *Encoder) error {
	for _, b := range f.held {
		e.Body(b)
	}

	for _, ref := range f.stored {
		if err := f.encodeStored(ctx, e, ref); err != nil {
			return err
		}
	}

	return e.State(f.state)
}

// encodeStored keeps the place of a body in the storage engine, or takes its
// bytes when the destination asks for them.
func (f frozenBodies) encodeStored(ctx context.Context, e *Encoder, ref *BodyRef) error {
	switch {
	case ref.Engine == nil: // taken by an earlier Encode
		e.Body(ref.body)
	case f.load == nil:
		e.stored = append(e.stored, *ref.Engine)
	default:
		data, err := f.load(ctx, *ref.Engine)
		if err != nil {
			return fmt.Errorf("%w: %s/%s in the storage engine: %w", ErrBodyMissing, ref.Engine.Bucket, ref.Engine.Key, err)
		}

		if int64(len(data)) != ref.Size {
			return fmt.Errorf("%w: %s/%s in the storage engine has %d bytes, want %d",
				ErrBodyMissing, ref.Engine.Bucket, ref.Engine.Key, len(data), ref.Size)
		}

		ref.body, ref.Engine = memstore.NewBody(data), nil
		e.Body(ref.body)
	}

	return nil
}
