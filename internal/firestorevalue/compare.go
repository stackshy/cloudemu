package firestorevalue

import (
	"bytes"
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
)

// A map holding vectorTypeKey with the value vectorTypeName is a vector, with
// its elements in the array vectorElementsKey.
const (
	vectorTypeKey     = "__type__"
	vectorTypeName    = "__vector__"
	vectorElementsKey = "value"
)

// typeRank is the position of a value type in Firestore's value type order.
type typeRank int

const (
	rankNull typeRank = iota
	rankBool
	rankNumber
	rankTimestamp
	rankString
	rankBytes
	rankReference
	rankGeoPoint
	rankArray
	rankVector
	rankMap
)

// SameType reports whether a and b are of one type in Firestore's value type
// order, where integers and doubles are both numbers. A range filter only
// matches values of the type of its operand.
func SameType(a, b any) bool { return rankOf(a) == rankOf(b) }

// Compare orders two document values the way Firestore does and returns -1, 0
// or 1: first by type, then by the rule of that type. A value of a type
// Firestore does not have compares as its text, which is how it is returned to
// clients.
func Compare(a, b any) int {
	ra, rb := rankOf(a), rankOf(b)
	if ra != rb {
		return cmp.Compare(ra, rb)
	}

	switch ra {
	case rankNull:
		return 0
	case rankArray:
		return compareArrays(a, b)
	case rankVector:
		return compareVectors(a, b)
	case rankMap:
		return compareMaps(a, b)
	default:
		return compareScalars(ra, a, b)
	}
}

func rankOf(v any) typeRank {
	switch v := v.(type) {
	case nil:
		return rankNull
	case []any:
		return rankArray
	case map[string]any:
		if v[vectorTypeKey] == vectorTypeName {
			return rankVector
		}

		return rankMap
	default:
		return scalarRank(v)
	}
}

func scalarRank(v any) typeRank {
	switch v.(type) {
	case bool:
		return rankBool
	case int, int32, int64, float64:
		return rankNumber
	case time.Time:
		return rankTimestamp
	case []byte:
		return rankBytes
	case Reference:
		return rankReference
	case GeoPoint, *GeoPoint:
		return rankGeoPoint
	default:
		return rankString
	}
}

// compareScalars compares two scalar values that both have the given rank.
func compareScalars(rank typeRank, a, b any) int {
	switch rank {
	case rankBool:
		return compareBools(a == true, b == true)
	case rankNumber:
		return compareNumbers(a, b)
	case rankTimestamp:
		at, _ := a.(time.Time)
		bt, _ := b.(time.Time)

		return at.Compare(bt)
	case rankBytes:
		ab, _ := a.([]byte)
		bb, _ := b.([]byte)

		return bytes.Compare(ab, bb)
	case rankReference:
		ar, _ := a.(Reference)
		br, _ := b.(Reference)

		return ComparePaths(string(ar), string(br))
	case rankGeoPoint:
		return compareGeoPoints(geoPoint(a), geoPoint(b))
	default:
		return strings.Compare(fmt.Sprint(a), fmt.Sprint(b))
	}
}

func compareBools(a, b bool) int {
	switch {
	case a == b:
		return 0
	case b:
		return -1
	default:
		return 1
	}
}

// compareNumbers orders integers and doubles together by their exact value, so
// integers above 2^53 that a double cannot tell apart stay different. NaN sorts
// before every other number.
func compareNumbers(a, b any) int {
	ai, aIsInt := integer(a)
	bi, bIsInt := integer(b)
	af, _ := a.(float64)
	bf, _ := b.(float64)

	switch {
	case aIsInt && bIsInt:
		return cmp.Compare(ai, bi)
	case aIsInt:
		return compareIntToDouble(ai, bf)
	case bIsInt:
		return -compareIntToDouble(bi, af)
	default:
		return cmp.Compare(af, bf)
	}
}

func integer(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	default:
		return 0, false
	}
}

func compareIntToDouble(i int64, f float64) int {
	const limit = -float64(math.MinInt64) // 2^63, the first double above every int64

	switch {
	case f >= limit:
		return -1
	case math.IsNaN(f) || f < -limit:
		return 1
	}

	whole := math.Trunc(f)
	if c := cmp.Compare(i, int64(whole)); c != 0 {
		return c
	}

	return cmp.Compare(whole, f)
}

func geoPoint(v any) GeoPoint {
	if p, ok := v.(*GeoPoint); ok && p != nil {
		return *p
	}

	g, _ := v.(GeoPoint)

	return g
}

func compareGeoPoints(a, b GeoPoint) int {
	return cmp.Or(cmp.Compare(a.Latitude, b.Latitude), cmp.Compare(a.Longitude, b.Longitude))
}

// ComparePaths orders two resource paths segment by segment, so a path sorts
// right after its parent.
func ComparePaths(a, b string) int {
	return slices.Compare(strings.Split(a, "/"), strings.Split(b, "/"))
}

// compareArrays compares element by element; a prefix sorts first.
func compareArrays(a, b any) int {
	aa, _ := a.([]any)
	ba, _ := b.([]any)

	return slices.CompareFunc(aa, ba, Compare)
}

// compareVectors compares by dimension, then element by element.
func compareVectors(a, b any) int {
	am, _ := a.(map[string]any)
	bm, _ := b.(map[string]any)
	av, _ := am[vectorElementsKey].([]any)
	bv, _ := bm[vectorElementsKey].([]any)

	return cmp.Or(cmp.Compare(len(av), len(bv)), compareArrays(av, bv))
}

// compareMaps compares the fields in key order, each by key and then by value;
// a map whose fields are a prefix of the other's sorts first.
func compareMaps(a, b any) int {
	am, _ := a.(map[string]any)
	bm, _ := b.(map[string]any)

	ak, bk := slices.Sorted(maps.Keys(am)), slices.Sorted(maps.Keys(bm))

	for i := range min(len(ak), len(bk)) {
		if c := cmp.Or(strings.Compare(ak[i], bk[i]), Compare(am[ak[i]], bm[bk[i]])); c != 0 {
			return c
		}
	}

	return cmp.Compare(len(ak), len(bk))
}
