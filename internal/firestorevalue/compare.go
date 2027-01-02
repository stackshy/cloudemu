package firestorevalue

import (
	"bytes"
	"cmp"
	"fmt"
	"maps"
	"math"
	"math/big"
	"slices"
	"strings"
	"time"
)

// The value types in the order Firestore sorts them.
const (
	rankNull = iota
	rankBool
	rankNaN
	rankNumber
	rankTime
	rankString
	rankBytes
	rankReference
	rankGeoPoint
	rankArray
	rankVector
	rankMap
)

// A map holding VectorTypeKey with the value VectorTypeName is a vector, the
// one use of a reserved field name a client may store. Its elements are under
// vectorElementsKey.
const (
	VectorTypeKey     = "__type__"
	VectorTypeName    = "__vector__"
	vectorElementsKey = "value"
)

// Compare orders two stored field values as Firestore does: first by type
// (null, boolean, number, timestamp, string, bytes, reference, geo point,
// array, vector, map), then by value. NaN sorts before every other number, a timestamp
// by its instant, arrays and maps element by element. A Go value of another
// type compares as the string it is written as on the wire.
func Compare(a, b any) int {
	ra, a := rank(a)
	rb, b := rank(b)

	if ra != rb {
		return cmp.Compare(ra, rb)
	}

	switch ra {
	case rankBool:
		return compareBools(a.(bool), b.(bool)) //nolint:forcetypeassert // rank checked the type
	case rankNumber:
		return compareNumbers(a, b)
	case rankTime:
		return a.(time.Time).Compare(b.(time.Time)) //nolint:forcetypeassert // rank checked the type
	case rankString:
		return strings.Compare(a.(string), b.(string)) //nolint:forcetypeassert // rank checked the type
	case rankBytes:
		return bytes.Compare(a.([]byte), b.([]byte)) //nolint:forcetypeassert // rank checked the type
	}

	return compareComposite(ra, a, b)
}

func compareComposite(place int, a, b any) int {
	switch place {
	case rankReference:
		return slices.Compare(segments(a), segments(b))
	case rankGeoPoint:
		pa, pb := a.(GeoPoint), b.(GeoPoint) //nolint:forcetypeassert // rank checked the type

		return cmp.Or(cmp.Compare(pa.Latitude, pb.Latitude), cmp.Compare(pa.Longitude, pb.Longitude))
	case rankArray:
		return slices.CompareFunc(a.([]any), b.([]any), Compare) //nolint:forcetypeassert // rank checked the type
	case rankVector:
		return compareVectors(a.(map[string]any), b.(map[string]any)) //nolint:forcetypeassert // rank checked the type
	case rankMap:
		return compareMaps(a.(map[string]any), b.(map[string]any)) //nolint:forcetypeassert // rank checked the type
	default:
		return 0
	}
}

// rank returns the place of v's type and v in the one Go type Compare reads
// for it.
func rank(v any) (place int, val any) {
	switch x := v.(type) {
	case nil:
		return rankNull, nil
	case bool:
		return rankBool, x
	case int:
		return rankNumber, int64(x)
	case int32:
		return rankNumber, int64(x)
	case int64:
		return rankNumber, x
	case float64:
		if math.IsNaN(x) {
			return rankNaN, nil
		}

		return rankNumber, x
	case string:
		return rankString, x
	}

	return rankTyped(v)
}

func rankTyped(v any) (place int, val any) {
	switch x := v.(type) {
	case time.Time:
		return rankTime, x
	case []byte:
		return rankBytes, x
	case Reference:
		return rankReference, x
	case GeoPoint:
		return rankGeoPoint, x
	case *GeoPoint:
		if x == nil {
			return rankNull, nil
		}

		return rankGeoPoint, *x
	case []any:
		return rankArray, x
	case map[string]any:
		if x[VectorTypeKey] == VectorTypeName {
			return rankVector, x
		}

		return rankMap, x
	default:
		return rankString, fmt.Sprintf("%v", x)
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

// compareNumbers compares int64 and float64 values without rounding.
func compareNumbers(a, b any) int {
	ia, aInt := a.(int64)
	ib, bInt := b.(int64)

	if aInt && bInt {
		return cmp.Compare(ia, ib)
	}

	fa, aFloat := a.(float64)
	fb, bFloat := b.(float64)

	if aFloat && bFloat {
		return cmp.Compare(fa, fb)
	}

	return bigFloat(a).Cmp(bigFloat(b))
}

func bigFloat(v any) *big.Float {
	if n, ok := v.(int64); ok {
		return new(big.Float).SetInt64(n)
	}

	f, _ := v.(float64)

	return big.NewFloat(f)
}

// segments splits a document reference, which sorts path segment by segment.
func segments(v any) []string {
	ref, _ := v.(Reference)

	return strings.Split(string(ref), "/")
}

// compareMaps compares two maps key by key in key order, each key before its
// value; a map that is the start of the other sorts first.
func compareMaps(a, b map[string]any) int {
	ka, kb := slices.Sorted(maps.Keys(a)), slices.Sorted(maps.Keys(b))

	for i := range min(len(ka), len(kb)) {
		if c := cmp.Or(strings.Compare(ka[i], kb[i]), Compare(a[ka[i]], b[kb[i]])); c != 0 {
			return c
		}
	}

	return cmp.Compare(len(ka), len(kb))
}

// compareVectors compares by dimension, then element by element.
func compareVectors(a, b map[string]any) int {
	av, _ := a[vectorElementsKey].([]any)
	bv, _ := b[vectorElementsKey].([]any)

	return cmp.Or(cmp.Compare(len(av), len(bv)), slices.CompareFunc(av, bv, Compare))
}

// SameType reports whether a and b are of one type in Firestore's value type
// order, where integers, doubles and NaN are all numbers. A range filter only
// matches values of the type of its operand.
func SameType(a, b any) bool {
	ra, _ := rank(a)
	rb, _ := rank(b)

	if ra == rankNaN {
		ra = rankNumber
	}

	if rb == rankNaN {
		rb = rankNumber
	}

	return ra == rb
}
