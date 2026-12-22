package firestore

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

// Kinds of a typed snapshot value. Plain JSON cannot tell a timestamp from a
// string or an integer from a double, so every document value is written with
// its kind.
const (
	kindNull      = "null"
	kindBool      = "bool"
	kindString    = "string"
	kindInteger   = "integer"
	kindDouble    = "double"
	kindNumber    = "number"
	kindTimestamp = "timestamp"
	kindBytes     = "bytes"
	kindReference = "reference"
	kindGeoPoint  = "geopoint"
	kindArray     = "array"
	kindMap       = "map"
	kindJSON      = "json"
)

type typedValue struct {
	Kind  string          `json:"k"`
	Value json.RawMessage `json:"v,omitempty"`
}

func typed(kind string, v any) (typedValue, error) {
	raw, err := json.Marshal(v)

	return typedValue{Kind: kind, Value: raw}, err
}

func encodeItem(item map[string]any) (map[string]typedValue, error) {
	out := make(map[string]typedValue, len(item))

	for k, v := range item {
		tv, err := encodeValue(v)
		if err != nil {
			return nil, fmt.Errorf("field %q: %w", k, err)
		}

		out[k] = tv
	}

	return out, nil
}

func encodeValue(v any) (typedValue, error) {
	switch x := v.(type) {
	case nil:
		return typedValue{Kind: kindNull}, nil
	case bool:
		return typed(kindBool, x)
	case string:
		return typed(kindString, x)
	case int, int32, int64:
		return typed(kindInteger, x)
	case float64:
		// As text so NaN and the infinities survive.
		return typed(kindDouble, strconv.FormatFloat(x, 'g', -1, 64))
	case []any:
		return encodeArray(x)
	case map[string]any:
		m, err := encodeItem(x)
		if err != nil {
			return typedValue{}, err
		}

		return typed(kindMap, m)
	default:
		return encodeCarrier(v)
	}
}

// encodeCarrier encodes the non-primitive value types. Anything else (a type a
// library caller stored) is kept as plain JSON.
func encodeCarrier(v any) (typedValue, error) {
	switch x := v.(type) {
	case time.Time:
		return typed(kindTimestamp, x)
	case []byte:
		return typed(kindBytes, base64.StdEncoding.EncodeToString(x))
	case firestorevalue.Reference:
		return typed(kindReference, x)
	case firestorevalue.GeoPoint:
		return typed(kindGeoPoint, x)
	case *firestorevalue.GeoPoint:
		return typed(kindGeoPoint, x)
	case expr.Number:
		return typed(kindNumber, string(x))
	default:
		return typed(kindJSON, v)
	}
}

func encodeArray(x []any) (typedValue, error) {
	out := make([]typedValue, len(x))

	for i, el := range x {
		tv, err := encodeValue(el)
		if err != nil {
			return typedValue{}, err
		}

		out[i] = tv
	}

	return typed(kindArray, out)
}

func decodeItem(item map[string]typedValue) (map[string]any, error) {
	out := make(map[string]any, len(item))

	for k, tv := range item {
		v, err := decodeValue(tv)
		if err != nil {
			return nil, fmt.Errorf("field %q: %w", k, err)
		}

		out[k] = v
	}

	return out, nil
}

func as[T any](raw json.RawMessage) (T, error) {
	var out T

	err := json.Unmarshal(raw, &out)

	return out, err
}

//nolint:gocritic // hugeParam: typedValue is two words and a slice header
func decodeValue(tv typedValue) (any, error) {
	switch tv.Kind {
	case kindNull:
		return nil, nil
	case kindBool:
		return as[bool](tv.Value)
	case kindString:
		return as[string](tv.Value)
	case kindInteger:
		return as[int64](tv.Value)
	case kindDouble:
		s, err := as[string](tv.Value)
		if err != nil {
			return nil, err
		}

		return strconv.ParseFloat(s, 64)
	case kindArray:
		return decodeArray(tv.Value)
	case kindMap:
		m, err := as[map[string]typedValue](tv.Value)
		if err != nil {
			return nil, err
		}

		return decodeItem(m)
	default:
		return decodeCarrier(tv)
	}
}

//nolint:gocritic // hugeParam: typedValue is two words and a slice header
func decodeCarrier(tv typedValue) (any, error) {
	switch tv.Kind {
	case kindTimestamp:
		return as[time.Time](tv.Value)
	case kindBytes:
		return as[[]byte](tv.Value)
	case kindReference:
		return as[firestorevalue.Reference](tv.Value)
	case kindGeoPoint:
		return as[*firestorevalue.GeoPoint](tv.Value)
	case kindNumber:
		s, err := as[string](tv.Value)

		return expr.Number(s), err
	case kindJSON:
		v, err := as[any](tv.Value)

		return expr.RetypeValue(v), err
	default:
		return nil, fmt.Errorf("unknown value kind %q", tv.Kind)
	}
}

func decodeArray(raw json.RawMessage) (any, error) {
	in, err := as[[]typedValue](raw)
	if err != nil {
		return nil, err
	}

	out := make([]any, len(in))

	for i, tv := range in {
		if out[i], err = decodeValue(tv); err != nil {
			return nil, err
		}
	}

	return out, nil
}

// decodeLegacyItem reads a document from a snapshot written before values
// carried their kind. The kinds were lost when it was written, so this is best
// effort: the commit timestamps are parsed back, a whole JSON number becomes an
// integer and any other a double (so a double such as 2.0 returns as an
// integer), and timestamps, bytes, references and geo points in fields stay the
// strings and maps they were saved as.
func decodeLegacyItem(raw json.RawMessage) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var item map[string]any
	if err := dec.Decode(&item); err != nil {
		return nil, err
	}

	item = expr.RetypeItem(item)

	for k, v := range item {
		item[k] = legacyValue(v)

		// The wire layer's commit timestamps, under its NUL-prefixed keys.
		if s, ok := v.(string); ok && (k == "\x00createTime" || k == "\x00updateTime") {
			if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
				item[k] = t
			}
		}
	}

	return item, nil
}

func legacyValue(v any) any {
	switch x := v.(type) {
	case json.Number:
		if !strings.ContainsAny(x.String(), ".eE") {
			if n, err := x.Int64(); err == nil {
				return n
			}
		}

		f, _ := x.Float64()

		return f
	case []any:
		for i := range x {
			x[i] = legacyValue(x[i])
		}

		return x
	case map[string]any:
		for k := range x {
			x[k] = legacyValue(x[k])
		}

		return x
	default:
		return v
	}
}
