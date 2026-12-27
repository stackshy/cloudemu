package firestorevalue_test

import (
	"math"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
)

// TestCompare lists values in ascending order; values in one group are equal.
func TestCompare(t *testing.T) {
	at := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	vector := func(elems ...any) map[string]any { return map[string]any{"__type__": "__vector__", "value": elems} }

	order := [][]any{
		{nil},
		{false},
		{true},
		{math.NaN()},
		{math.Inf(-1)},
		{-math.MaxFloat64},
		{int64(math.MinInt64), float64(math.MinInt64)},
		{-1.5},
		{int64(-1), -1, int32(-1), -1.0},
		{-0.5},
		{int64(0), 0.0},
		{1.5},
		{int64(2)},
		{int64(1) << 53, float64(1 << 53)},
		{int64(1)<<53 + 1},
		{int64(math.MaxInt64)},
		{float64(1 << 63)},
		{math.Inf(1)},
		{at, at.In(time.FixedZone("x", 3600))},
		{at.Add(time.Microsecond)},
		{""},
		{"B"},
		{"a"},
		{"é"},
		{[]byte{}},
		{[]byte{1}},
		{[]byte{1, 0}},
		{firestorevalue.Reference("p/a/c/d")},
		{firestorevalue.Reference("p/a/c/d/s/x")},
		{firestorevalue.Reference("p/a/c-1/d")},
		{firestorevalue.GeoPoint{Latitude: 1, Longitude: 2}, &firestorevalue.GeoPoint{Latitude: 1, Longitude: 2}},
		{firestorevalue.GeoPoint{Latitude: 1, Longitude: 3}},
		{&firestorevalue.GeoPoint{Latitude: 2, Longitude: -9}},
		{[]any{}},
		{[]any{1, 2, 3}, []any{1.0, 2.0, 3.0}},
		{[]any{1, 2, 3, 1}},
		{[]any{2}},
		{vector(9.0)},
		{vector(1.0, 2.0)},
		{vector(1.0, 3.0)},
		// The documented map examples.
		{map[string]any{"a": "aaa", "b": "baz"}},
		{map[string]any{"a": "foo", "b": "bar"}},
		{map[string]any{"a": "foo", "b": "bar", "c": "qux"}},
		{map[string]any{"a": "foo", "b": "baz"}},
		{map[string]any{"b": "aaa", "c": "baz"}},
	}

	for i, as := range order {
		for j, bs := range order {
			want := min(1, max(-1, i-j))

			for _, a := range as {
				for _, b := range bs {
					if got := firestorevalue.Compare(a, b); got != want {
						t.Errorf("Compare(%#v, %#v) = %d, want %d", a, b, got, want)
					}
				}
			}
		}
	}
}

func TestSameType(t *testing.T) {
	for _, tc := range []struct {
		a, b any
		want bool
	}{
		{int64(1), 1.5, true},
		{firestorevalue.GeoPoint{}, &firestorevalue.GeoPoint{}, true},
		{"a", firestorevalue.Reference("a"), false},
		{"a", []byte("a"), false},
		{nil, false, false},
		{map[string]any{}, map[string]any{"__type__": "__vector__"}, false},
	} {
		if got := firestorevalue.SameType(tc.a, tc.b); got != tc.want {
			t.Errorf("SameType(%#v, %#v) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}
