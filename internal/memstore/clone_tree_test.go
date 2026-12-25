package memstore

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// randomTree builds a JSON-shaped value of at most depth levels.
func randomTree(r *rand.Rand, depth int) any {
	if depth == 0 {
		return randomScalar(r)
	}

	switch r.IntN(6) {
	case 0:
		m := map[string]any{}
		for i := range r.IntN(4) {
			m[fmt.Sprintf("k%d", i)] = randomTree(r, depth-1)
		}

		return m
	case 1:
		a := make([]any, r.IntN(4))
		for i := range a {
			a[i] = randomTree(r, depth-1)
		}

		return a
	case 2:
		return json.RawMessage(fmt.Sprintf(`{"n":%d}`, r.IntN(100)))
	default:
		return randomScalar(r)
	}
}

func randomScalar(r *rand.Rand) any {
	switch r.IntN(5) {
	case 0:
		return nil
	case 1:
		return r.IntN(2) == 0
	case 2:
		return float64(r.IntN(1000))
	case 3:
		return json.Number(fmt.Sprint(r.IntN(1000)))
	default:
		return fmt.Sprintf("s%d", r.IntN(1000))
	}
}

// scribble changes every map, slice and raw message reachable from v in
// place.
func scribble(v any) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			scribble(e)
			x[k] = "changed"
		}

		x["added"] = true
	case []any:
		for i, e := range x {
			scribble(e)
			x[i] = "changed"
		}
	case json.RawMessage:
		for i := range x {
			x[i] = 'x'
		}
	}
}

// TestCloneTreeFuzz: mutating the copy never changes the original, and the
// copy equals the original before the mutation.
func TestCloneTreeFuzz(t *testing.T) {
	for seed := range uint64(500) {
		r := rand.New(rand.NewPCG(seed, 1))
		orig := map[string]any{"root": randomTree(r, 4), "list": []any{randomTree(r, 3)}}

		want, err := json.Marshal(orig)
		require.NoError(t, err)

		cp := CloneTree(orig)
		require.True(t, reflect.DeepEqual(orig, cp), "seed %d: clone differs from the original", seed)

		scribble(cp)

		got, err := json.Marshal(orig)
		require.NoError(t, err)
		require.JSONEq(t, string(want), string(got), "seed %d: changing the clone changed the original", seed)
	}
}

// TestCloneTreeKeepsType: typed nils and typed containers come back with the
// same dynamic type, so a generated `.(T)` assertion holds.
func TestCloneTreeKeepsType(t *testing.T) {
	type named map[string]any

	cases := []any{
		nil, "s", 1.5, true, json.Number("7"),
		map[string]any(nil), []any(nil), json.RawMessage(nil), []byte(nil),
		map[string]any{"a": []any{1.0}}, []any{map[string]any{}},
		map[string]string{"a": "b"}, []string{"a"},
		named{"a": map[string]any{"b": 1.0}},
		[]map[string]any{{"a": 1.0}}, map[string][]string{"a": {"b"}},
		[2][]int{{1}, {2}}, &struct{ A []int }{A: []int{1}},
	}

	for _, c := range cases {
		got := CloneTree(c)
		assert.Equal(t, reflect.TypeOf(c), reflect.TypeOf(got), "%#v", c)
		assert.True(t, reflect.DeepEqual(c, got), "%#v != %#v", c, got)
	}
}

// TestCloneTreeTypedContainers: the reflection path copies nested typed
// containers instead of sharing them.
func TestCloneTreeTypedContainers(t *testing.T) {
	type rec struct {
		Tags  map[string]string
		Items []map[string]any
		inner []int
	}

	orig := &rec{
		Tags:  map[string]string{"a": "b"},
		Items: []map[string]any{{"k": []any{"v"}}},
		inner: []int{1},
	}

	cp, ok := CloneTree(orig).(*rec)
	require.True(t, ok)

	cp.Tags["a"] = "changed"
	cp.Items[0]["k"].([]any)[0] = "changed"

	assert.Equal(t, "b", orig.Tags["a"])
	assert.Equal(t, "v", orig.Items[0]["k"].([]any)[0])
	assert.Equal(t, orig.inner, cp.inner, "unexported fields are copied by value")
}
