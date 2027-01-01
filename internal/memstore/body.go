package memstore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"slices"
	"sync/atomic"
)

// PageChunkSize is the most bytes NewBody and an edit (WriteAt, Zero, Append) put
// in one chunk, so a small write copies one chunk and not the whole object.
const PageChunkSize = 4 << 20

// Chunk is a run of bytes that never changes. Bodies share chunks, and a
// saved state holds each distinct chunk once, under its digest.
type Chunk struct {
	data []byte
	hash *atomic.Pointer[string] // points to nil until the first Digest
}

// NewChunk returns a chunk of data, which the caller gives up.
func NewChunk(data []byte) *Chunk { return newChunk(data) }

func newChunk(data []byte) *Chunk { return &Chunk{data: data, hash: &atomic.Pointer[string]{}} }

// Len returns the number of bytes.
func (c *Chunk) Len() int { return len(c.data) }

// Digest returns the hex SHA-256 of the bytes. It is computed on first need
// and kept.
func (c *Chunk) Digest() string {
	if s := c.hash.Load(); s != nil {
		return *s
	}

	sum := sha256.Sum256(c.data)
	s := hex.EncodeToString(sum[:])
	c.hash.Store(&s)

	return s
}

// Digested returns the digest when it was computed before. It never hashes.
func (c *Chunk) Digested() (hash string, ok bool) {
	if s := c.hash.Load(); s != nil {
		return *s, true
	}

	return "", false
}

// WriteTo writes the bytes of c to w.
func (c *Chunk) WriteTo(w io.Writer) (int64, error) {
	n, err := w.Write(c.data)

	return int64(n), err
}

// MarshalJSON writes the bytes as a base64 string.
func (c *Chunk) MarshalJSON() ([]byte, error) { return json.Marshal(c.data) }

// UnmarshalJSON reads what MarshalJSON wrote. It is for a new Chunk only.
func (c *Chunk) UnmarshalJSON(b []byte) error {
	var data []byte
	if err := json.Unmarshal(b, &data); err != nil {
		return err
	}

	*c = *newChunk(data)

	return nil
}

// Body is the content of an object as immutable chunks. It is a value: an edit
// returns a new Body and leaves every Body and chunk that exists as it is, so
// a copy of the struct is a snapshot of the content. The zero Body is empty.
//
// The bytes of a stored Body are in a storage engine (StoredBody). It has a
// length and no chunks: read it with storageengine.Load.
type Body struct {
	chunks []*Chunk
	size   int64
	stored *StoredRef
}

// StoredRef names bytes in a storage engine. Its fields are those of
// config.StorageRef, which this package cannot import.
type StoredRef struct {
	Namespace string `json:"namespace"`
	Bucket    string `json:"bucket"`
	Key       string `json:"key"`
	Version   string `json:"version,omitempty"`
}

// StoredBody returns the Body of the size bytes at ref. Nothing writes other
// bytes to ref while a Body names it.
func StoredBody(ref StoredRef, size int64) Body { return Body{size: size, stored: &ref} }

// Stored returns where the bytes of b are when a storage engine holds them.
func (b Body) Stored() (ref StoredRef, ok bool) {
	if b.stored == nil {
		return StoredRef{}, false
	}

	return *b.stored, true
}

// NewBody returns a Body holding a copy of b, in chunks of PageChunkSize, so
// nothing that saves or restores it needs a buffer for a whole large object.
func NewBody(b []byte) Body {
	if len(b) == 0 {
		return Body{}
	}

	var cs []*Chunk
	for piece := range slices.Chunk(slices.Clone(b), PageChunkSize) {
		cs = append(cs, newChunk(piece))
	}

	return BodyFromChunks(cs)
}

// BodyFromChunks returns the Body made of cs in order.
func BodyFromChunks(cs []*Chunk) Body {
	b := Body{chunks: cs}
	for _, c := range cs {
		b.size += int64(len(c.data))
	}

	return b
}

// Len returns the number of bytes.
func (b Body) Len() int64 { return b.size }

// Bytes returns a copy of the content, never nil.
func (b Body) Bytes() []byte {
	out := make([]byte, 0, b.size)
	for _, c := range b.chunks {
		out = append(out, c.data...)
	}

	return out
}

// Chunks returns the chunks in order. They are shared and read-only.
func (b Body) Chunks() []*Chunk { return slices.Clone(b.chunks) }

// WriteAt returns b with p written at off, growing it with zeros when the
// write ends past the end. Only the chunks the write touches are copied.
func (b Body) WriteAt(p []byte, off int64) Body {
	return b.edit(off, int64(len(p)), func(dst []byte, at int64) *Chunk {
		out := slices.Clone(dst)
		skip := max(off-at, 0)
		copy(out[skip:], p[max(at-off, 0):])

		return newChunk(out)
	})
}

// Zero returns b with n bytes at off set to zero, growing it when the range
// ends past the end.
func (b Body) Zero(off, n int64) Body {
	var blank *Chunk // every whole piece the range covers is this one chunk

	return b.edit(off, n, func(dst []byte, at int64) *Chunk {
		size := int64(len(dst))
		if at >= off && at+size <= off+n {
			if blank == nil || int64(blank.Len()) != size {
				blank = newChunk(make([]byte, size))
			}

			return blank
		}

		out := slices.Clone(dst)
		clear(out[max(off-at, 0):min(off+n-at, size)])

		return newChunk(out)
	})
}

// Append returns b with a copy of p at the end. It joins p with a small last
// chunk, so many small appends do not make many small chunks.
func (b Body) Append(p []byte) Body {
	if len(p) == 0 {
		return b
	}

	cs := slices.Clone(b.chunks)

	if n := len(cs); n > 0 && cs[n-1].Len()+len(p) <= PageChunkSize {
		cs[n-1] = newChunk(slices.Concat(cs[n-1].data, p))
	} else {
		cs = append(cs, NewBody(p).chunks...)
	}

	return Body{chunks: cs, size: b.size + int64(len(p))}
}

// edit returns b, grown to hold [off, off+n), with every piece that overlaps
// the range replaced by repl(piece, offset of the piece). Chunks outside the
// range are kept, and a touched chunk is first cut into pieces of at most
// PageChunkSize that share its bytes.
func (b Body) edit(off, n int64, repl func(piece []byte, at int64) *Chunk) Body {
	if n <= 0 {
		return b
	}

	out := Body{chunks: make([]*Chunk, 0, len(b.chunks)+1), size: max(b.size, off+n)}

	var at int64

	for _, c := range b.grown(off + n) {
		end := at + int64(len(c.data))
		if end <= off || at >= off+n {
			out.chunks = append(out.chunks, c)
			at = end

			continue
		}

		for piece := range slices.Chunk(c.data, PageChunkSize) {
			next := at + int64(len(piece))
			if next <= off || at >= off+n {
				out.chunks = append(out.chunks, newChunk(piece))
			} else {
				out.chunks = append(out.chunks, repl(piece, at))
			}

			at = next
		}
	}

	return out
}

// grown returns b's chunks followed by enough zero chunks to reach size.
func (b Body) grown(size int64) []*Chunk {
	missing := size - b.size
	if missing <= 0 {
		return b.chunks
	}

	cs := slices.Clone(b.chunks)
	blank := newChunk(make([]byte, min(missing, PageChunkSize)))

	for ; missing >= int64(blank.Len()); missing -= int64(blank.Len()) {
		cs = append(cs, blank)
	}

	if missing > 0 {
		cs = append(cs, newChunk(make([]byte, missing)))
	}

	return cs
}
