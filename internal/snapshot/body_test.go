package snapshot_test

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

type bodyState struct {
	A *snapshot.BodyRef `json:"a"`
	B *snapshot.BodyRef `json:"b"`
}

// encodeBodies encodes a state with the two bodies into table and returns the
// segment and the refs in it.
func encodeBodies(t *testing.T, o snapshot.Options, table snapshot.BodyTable, a, b memstore.Body) (snapshot.Segment, bodyState) {
	t.Helper()

	bodies := snapshot.Bodies{Options: o}

	seg, err := snapshot.Encode(t.Context(), bodies.Frozen(bodyState{A: bodies.Ref(a), B: bodies.Ref(b)}), table)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}

	var got bodyState
	if err := json.Unmarshal(seg.State, &got); err != nil {
		t.Fatal(err)
	}

	return seg, got
}

// TestBodyRoundTrip: equal chunks are in the table once, the state holds only
// digests, and every ref opens to the bytes that went in.
func TestBodyRoundTrip(t *testing.T) {
	a := memstore.NewBody([]byte("same bytes"))
	b := memstore.NewBody([]byte("same bytes")).Append(make([]byte, memstore.PageChunkSize))
	table := snapshot.BodyTable{}

	seg, refs := encodeBodies(t, snapshot.Options{IncludeBodies: true}, table, a, b)

	if len(table) != 2 {
		t.Errorf("%d chunks in the table, want 2: the shared one and the zeros", len(table))
	}

	if strings.Contains(string(seg.State), "c2FtZSBieXRlcw") {
		t.Errorf("the state holds the bytes: %s", seg.State)
	}

	seg.Bodies = table

	for name, c := range map[string]struct {
		ref  *snapshot.BodyRef
		want memstore.Body
	}{"a": {refs.A, a}, "b": {refs.B, b}} {
		got, omitted, err := seg.Body(*c.ref)
		if err != nil || omitted || string(got.Bytes()) != string(c.want.Bytes()) {
			t.Errorf("%s: %d bytes, omitted %v, %v; want %d bytes", name, got.Len(), omitted, err, c.want.Len())
		}
	}
}

// TestBodyOmitted: without IncludeBodies a ref keeps the size, the table stays
// empty, and the restore is told that the bytes were left out. A body with no
// bytes was never left out.
func TestBodyOmitted(t *testing.T) {
	table := snapshot.BodyTable{}
	seg, refs := encodeBodies(t, snapshot.Options{}, table, memstore.NewBody([]byte("0123456789")), memstore.Body{})
	seg.Bodies = table

	if len(table) != 0 || refs.A.Size != 10 || refs.A.Chunks != nil {
		t.Errorf("table %d chunks, ref %+v; want none and size 10", len(table), refs.A)
	}

	if b, omitted, err := seg.Body(*refs.A); err != nil || !omitted || b.Len() != 0 {
		t.Errorf("left out body: %d bytes, omitted %v, %v", b.Len(), omitted, err)
	}

	if b, omitted, err := seg.Body(*refs.B); err != nil || omitted || b.Len() != 0 {
		t.Errorf("empty body: %d bytes, omitted %v, %v", b.Len(), omitted, err)
	}
}

// TestBodyKeptWhenSaved: without IncludeBodies a body is kept when the
// destination has all of its chunks, and only then.
func TestBodyKeptWhenSaved(t *testing.T) {
	saved := memstore.NewBody([]byte("saved"))
	digest := saved.Chunks()[0].Digest()
	partly := memstore.BodyFromChunks([]*memstore.Chunk{saved.Chunks()[0], memstore.NewBody([]byte("new")).Chunks()[0]})
	o := snapshot.Options{Saved: func(d string) bool { return d == digest }}

	_, refs := encodeBodies(t, o, snapshot.BodyTable{}, saved, partly)
	if refs.A.Chunks == nil || refs.B.Chunks != nil {
		t.Errorf("refs %+v and %+v, want only the first kept", refs.A, refs.B)
	}

	bodies := snapshot.Bodies{Options: o}
	if bodies.Kept(saved) == nil || bodies.Kept(partly) != nil {
		t.Error("Kept does not return the ref of the saved body alone")
	}
}

// TestBodyDamaged: a snapshot whose table lost a chunk, holds other bytes
// under a digest or disagrees on the size fails the restore.
func TestBodyDamaged(t *testing.T) {
	good := memstore.NewBody([]byte("good"))
	other := memstore.NewBody([]byte("evil")).Chunks()[0]
	digest := good.Chunks()[0].Digest()
	whole := snapshot.BodyTable{digest: good.Chunks()[0]}
	ref := snapshot.BodyRef{Size: 4, Chunks: []string{digest}}

	for name, c := range map[string]struct {
		table snapshot.BodySource
		ref   snapshot.BodyRef
	}{
		"no table":     {nil, ref},
		"no chunk":     {snapshot.BodyTable{}, ref},
		"null chunk":   {snapshot.BodyTable{digest: nil}, ref},
		"other bytes":  {snapshot.BodyTable{digest: other}, ref},
		"another size": {whole, snapshot.BodyRef{Size: 5, Chunks: ref.Chunks}},
	} {
		if _, _, err := (snapshot.Segment{Bodies: c.table}).Body(c.ref); !errors.Is(err, snapshot.ErrBodyMissing) {
			t.Errorf("%s: %v, want ErrBodyMissing", name, err)
		}
	}
}

// TestBodyEncodesTheSameTwice: a Frozen may be encoded more than once, at the
// same time too, and gives the same state.
func TestBodyEncodesTheSameTwice(t *testing.T) {
	bodies := snapshot.Bodies{Options: snapshot.Options{IncludeBodies: true}}
	state := bodyState{A: bodies.Ref(memstore.NewBody([]byte("later")))}

	f := bodies.Frozen(state)
	want := encode(t, f)

	if !strings.Contains(want, `"chunks":["`) {
		t.Errorf("no chunks in %s", want)
	}

	var wg sync.WaitGroup

	for range 4 {
		wg.Go(func() {
			seg, err := snapshot.Encode(t.Context(), f, snapshot.BodyTable{})
			if err != nil || string(seg.State) != want {
				t.Errorf("%s (%v), want %s", seg.State, err, want)
			}
		})
	}

	wg.Wait()
}
