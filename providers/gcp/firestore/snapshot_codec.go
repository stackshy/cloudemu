package firestore

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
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

var errUnknownKind = errors.New("unknown value kind")

type typedValue struct {
	Kind  string          `json:"k"`
	Value json.RawMessage `json:"v,omitempty"`
}

// documents are the documents of a collection by key. They are saved as typed
// values.
type documents map[string]map[string]any

// MarshalJSON writes every value with its kind.
func (d documents) MarshalJSON() ([]byte, error) {
	out := make(map[string]map[string]typedValue, len(d))

	for key, item := range d {
		doc, err := encodeItem(item)
		if err != nil {
			return nil, fmt.Errorf("document %q: %w", key, err)
		}

		out[key] = doc
	}

	return json.Marshal(out)
}

// UnmarshalJSON is the inverse of MarshalJSON.
func (d *documents) UnmarshalJSON(b []byte) error {
	var in map[string]map[string]typedValue
	if err := json.Unmarshal(b, &in); err != nil {
		return err
	}

	out := make(documents, len(in))

	for key, doc := range in {
		item, err := decodeItem(doc)
		if err != nil {
			return fmt.Errorf("document %q: %w", key, err)
		}

		out[key] = item
	}

	*d = out

	return nil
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
		return nil, fmt.Errorf("%w %q", errUnknownKind, tv.Kind)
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
