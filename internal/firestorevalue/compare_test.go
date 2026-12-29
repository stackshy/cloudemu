package firestorevalue

import (
	"math"
	"testing"
	"time"
)

// TestCompareOrder compares every pair of an ascending list of values.
func TestCompareOrder(t *testing.T) {
	noon := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	order := []any{
		nil, false, true,
		math.NaN(), math.Inf(-1), int64(-1), 0.5, 1, int64(1 << 53), int64(1<<53 + 1), math.Inf(1),
		noon.Add(time.Hour).In(time.FixedZone("", 5*3600)), noon.Add(2 * time.Hour),
		"", "a", "b",
		[]byte("a"), []byte("b"),
		Reference("p/c/a/x"), Reference("p/c/a!/x"),
		GeoPoint{Latitude: -1, Longitude: 5}, &GeoPoint{Latitude: 2, Longitude: 1}, &GeoPoint{Latitude: 2, Longitude: 3},
		[]any{}, []any{int64(1)}, []any{int64(1), &GeoPoint{}}, []any{int64(2)},
		map[string]any{}, map[string]any{"a": int64(1)}, map[string]any{"a": int64(1), "b": nil},
		map[string]any{"a": int64(2)}, map[string]any{"b": nil},
	}

	for i, a := range order {
		for j, b := range order {
			got := Compare(a, b)
			if (i < j) != (got < 0) || (i == j) != (got == 0) {
				t.Errorf("Compare(%v, %v) = %d, places %d and %d", a, b, got, i, j)
			}
		}
	}
}

func TestCompareEqualValues(t *testing.T) {
	noon := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	for _, p := range [][2]any{
		{math.NaN(), math.NaN()},
		{int64(1), 1.0},
		{noon, noon.In(time.FixedZone("", 5*3600+1800))},
		{GeoPoint{Latitude: 1}, &GeoPoint{Latitude: 1}},
		{[]any{&GeoPoint{Latitude: 1}}, []any{&GeoPoint{Latitude: 1}}},
	} {
		if got := Compare(p[0], p[1]); got != 0 {
			t.Errorf("Compare(%v, %v) = %d, want 0", p[0], p[1], got)
		}
	}
}
