package memstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync"
	"testing"
)

func pattern(n int, seed byte) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = seed + byte(i%251)
	}

	return out
}

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)

	return hex.EncodeToString(sum[:])
}

// TestBodyEditsMatchASlice applies the same edits to a Body and to a plain
// slice. The content is the same, and every Body made on the way keeps the
// content it had.
func TestBodyEditsMatchASlice(t *testing.T) {
	const big = 2*PageChunkSize + 1000

	type step struct {
		name string
		body func(Body) Body
		want func([]byte) []byte
	}

	write := func(p []byte, off int) step {
		return step{
			name: "write", body: func(b Body) Body { return b.WriteAt(p, int64(off)) },
			want: func(w []byte) []byte {
				w = append(w, make([]byte, max(off+len(p)-len(w), 0))...)
				copy(w[off:], p)

				return w
			},
		}
	}
	zero := func(off, n int) step {
		return step{
			name: "zero", body: func(b Body) Body { return b.Zero(int64(off), int64(n)) },
			want: func(w []byte) []byte {
				w = append(w, make([]byte, max(off+n-len(w), 0))...)
				clear(w[off : off+n])

				return w
			},
		}
	}
	add := func(p []byte) step {
		return step{
			name: "append", body: func(b Body) Body { return b.Append(p) },
			want: func(w []byte) []byte { return append(w, p...) },
		}
	}

	for name, start := range map[string][]byte{"empty": nil, "small": pattern(700, 3), "big": pattern(big, 5)} {
		t.Run(name, func(t *testing.T) {
			steps := []step{
				write(pattern(512, 9), 512), zero(600, 100), add(pattern(300, 11)), add(nil),
				write(pattern(PageChunkSize+20, 1), PageChunkSize-10), zero(0, PageChunkSize), zero(PageChunkSize-5, 10),
				zero(3*PageChunkSize, PageChunkSize+7), add(pattern(PageChunkSize, 2)), add(pattern(1, 4)), write(nil, 5),
			}

			b, want := NewBody(start), bytes.Clone(start)

			type version struct {
				body Body
				want []byte
			}

			seen := []version{{b, bytes.Clone(want)}}

			for i, s := range steps {
				b, want = s.body(b), s.want(want)
				if b.Len() != int64(len(want)) || !bytes.Equal(b.Bytes(), want) {
					t.Fatalf("step %d (%s): the body differs from the slice", i, s.name)
				}

				seen = append(seen, version{b, bytes.Clone(want)})
			}

			for i, v := range seen {
				if !bytes.Equal(v.body.Bytes(), v.want) {
					t.Errorf("the body after step %d changed later", i-1)
				}
			}
		})
	}
}

// TestBodyEditCopiesOnlyTouchedChunks writes one page into a body of several
// chunks: the other chunks are the same pointers.
func TestBodyEditCopiesOnlyTouchedChunks(t *testing.T) {
	before := NewBody(pattern(3*PageChunkSize, 1)).WriteAt(pattern(512, 2), 0) // cuts the chunk into pieces
	after := before.WriteAt(pattern(512, 3), PageChunkSize+512)

	was, is := before.Chunks(), after.Chunks()
	if len(was) != 3 || len(is) != 3 {
		t.Fatalf("%d and %d chunks, want 3 and 3", len(was), len(is))
	}

	for i, same := range []bool{true, false, true} {
		if (was[i] == is[i]) != same {
			t.Errorf("chunk %d shared = %v, want %v", i, was[i] == is[i], same)
		}
	}
}

// TestBodyBlankPagesShareOneChunk: a new page blob of any size holds one
// blank chunk, not its size in memory.
func TestBodyBlankPagesShareOneChunk(t *testing.T) {
	b := Body{}.Zero(0, 16*PageChunkSize)

	cs := b.Chunks()
	if len(cs) != 16 || b.Len() != 16*PageChunkSize {
		t.Fatalf("%d chunks, %d bytes", len(cs), b.Len())
	}

	for i, c := range cs {
		if c != cs[0] {
			t.Errorf("chunk %d is its own copy", i)
		}
	}
}

// TestBodyChunksAreBounded: a restore buffers one chunk at a time, so a large
// object must not be a single one.
func TestBodyChunksAreBounded(t *testing.T) {
	data := bytes.Repeat([]byte("0123456"), PageChunkSize/3)

	for name, b := range map[string]Body{"new": NewBody(data), "append": NewBody(data[:1]).Append(data[1:])} {
		if !bytes.Equal(b.Bytes(), data) {
			t.Errorf("%s: the content changed", name)
		}

		for _, c := range b.Chunks() {
			if c.Len() > PageChunkSize {
				t.Errorf("%s: a chunk of %d bytes, want at most %d", name, c.Len(), PageChunkSize)
			}
		}
	}
}

// TestBodyDoesNotShareItsInput: the caller keeps its slices, and Bytes hands
// out a copy.
func TestBodyDoesNotShareItsInput(t *testing.T) {
	in, more := []byte("first"), []byte("second")
	b := NewBody(in).Append(more)

	in[0], more[0] = 'X', 'X'
	b.Bytes()[0] = 'Y'

	if got := string(b.Bytes()); got != "firstsecond" {
		t.Errorf("body %q changed through a caller's slice", got)
	}

	if got := (Body{}).Bytes(); got == nil || len(got) != 0 {
		t.Errorf("bytes of the empty body = %#v, want an empty slice", got)
	}
}

// TestBodyDigestComputedOnce: the digest is the SHA-256 of the bytes, the
// chunk keeps the string it made first, and readers may ask at the same time.
func TestBodyDigestComputedOnce(t *testing.T) {
	data := pattern(PageChunkSize, 7)
	c := NewBody(data).Chunks()[0]

	if _, ok := c.Digested(); ok {
		t.Error("a chunk nobody hashed has a digest")
	}

	var wg sync.WaitGroup

	for range 8 {
		wg.Go(func() {
			if got := c.Digest(); got != digestOf(data) {
				t.Errorf("digest %s, want %s", got, digestOf(data))
			}
		})
	}

	wg.Wait()

	if got, ok := c.Digested(); !ok || got != digestOf(data) {
		t.Errorf("Digested = %s, %v after Digest", got, ok)
	}

	if n := testing.AllocsPerRun(1, func() { c.Digest() }); n != 0 {
		t.Errorf("%v allocations for a digest that is known", n)
	}
}

// TestBodyChunkJSON: a chunk is its base64 in JSON and comes back with the
// same digest.
func TestBodyChunkJSON(t *testing.T) {
	c := NewBody([]byte("chunk")).Chunks()[0]

	b, err := json.Marshal(c)
	if err != nil || string(b) != `"Y2h1bms="` {
		t.Fatalf("Marshal = %s, %v", b, err)
	}

	var back Chunk
	if err := json.Unmarshal(b, &back); err != nil || back.Digest() != c.Digest() {
		t.Errorf("Unmarshal: %v, digest %s, want %s", err, back.Digest(), c.Digest())
	}
}

// TestBodyConcurrentEdits edits and reads one body from many goroutines; run
// it with -race.
func TestBodyConcurrentEdits(t *testing.T) {
	data := pattern(4096, 1)
	b := NewBody(data)

	var wg sync.WaitGroup

	for i := range 16 {
		wg.Go(func() {
			_ = b.WriteAt([]byte{byte(i)}, int64(i)).Zero(100, 100).Append(data)

			if !bytes.Equal(b.Bytes(), data) || b.Chunks()[0].Digest() != digestOf(data) {
				t.Error("an edit changed the body it started from")
			}
		})
	}

	wg.Wait()
}
