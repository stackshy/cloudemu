package driver

import (
	"encoding/base64"
	"fmt"
	"strconv"

	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

// MarshalAttributeValue wraps a plain Go value (as the in-memory providers store
// items) into a single DynamoDB AttributeValue wire map, e.g. "x" -> {"S":"x"}.
// It is the canonical native->AV encoder, shared by the DynamoDB wire codec and
// by DynamoDB stream event delivery so both render identical AttributeValue JSON.
func MarshalAttributeValue(v any) map[string]any {
	if av, ok := marshalBinaryOrSet(v); ok {
		return av
	}

	switch val := v.(type) {
	case string:
		return map[string]any{"S": val}
	case float64:
		return map[string]any{"N": strconv.FormatFloat(val, 'f', -1, 64)}
	case int:
		return map[string]any{"N": strconv.Itoa(val)}
	case int64:
		return map[string]any{"N": strconv.FormatInt(val, 10)}
	case bool:
		return map[string]any{"BOOL": val}
	case nil:
		return map[string]any{"NULL": true}
	case []any:
		return marshalList(val)
	case map[string]any:
		return map[string]any{"M": MarshalItem(val)}
	default:
		return map[string]any{"S": fmt.Sprintf("%v", val)}
	}
}

// marshalBinaryOrSet encodes the exact-decimal Number (N), the binary scalar (B)
// and the set types (SS/NS/BS), keeping MarshalAttributeValue's type switch
// within the complexity budget.
func marshalBinaryOrSet(v any) (map[string]any, bool) {
	switch val := v.(type) {
	case expr.Number:
		return map[string]any{"N": string(val)}, true
	case []byte:
		return map[string]any{"B": base64.StdEncoding.EncodeToString(val)}, true
	case expr.StringSet:
		return map[string]any{"SS": []string(val)}, true
	case expr.NumberSet:
		return map[string]any{"NS": formatNumberSet(val)}, true
	case expr.BinarySet:
		return map[string]any{"BS": formatBinarySet(val)}, true
	default:
		return nil, false
	}
}

// formatNumberSet renders an NS to the wire as an array of its exact decimal
// strings, so elements beyond float64 precision encode without corruption.
func formatNumberSet(ns expr.NumberSet) []string {
	out := make([]string, 0, len(ns))
	for _, n := range ns {
		out = append(out, string(n))
	}

	return out
}

func formatBinarySet(bs expr.BinarySet) []string {
	out := make([]string, 0, len(bs))
	for _, b := range bs {
		out = append(out, base64.StdEncoding.EncodeToString(b))
	}

	return out
}

func marshalList(list []any) map[string]any {
	items := make([]any, 0, len(list))
	for _, elem := range list {
		items = append(items, MarshalAttributeValue(elem))
	}

	return map[string]any{"L": items}
}

// MarshalItem converts a plain item map to its DynamoDB AttributeValue wire form,
// AV-encoding every attribute value. A nil item stays nil.
func MarshalItem(item map[string]any) map[string]any {
	if item == nil {
		return nil
	}

	out := make(map[string]any, len(item))
	for k, v := range item {
		out[k] = MarshalAttributeValue(v)
	}

	return out
}

// UnmarshalItem converts a DynamoDB wire-format item to a plain map.
// Wire: {"pk": {"S": "val"}, "age": {"N": "25"}} becomes {"pk": "val", "age": expr.Number("25")}.
func UnmarshalItem(wire map[string]any) map[string]any {
	if wire == nil {
		return nil
	}

	item := make(map[string]any, len(wire))

	for k, v := range wire {
		item[k] = UnmarshalAttributeValue(v)
	}

	return item
}

// UnmarshalAttributeValue extracts the plain value from a DynamoDB AttributeValue.
func UnmarshalAttributeValue(v any) any {
	av, ok := v.(map[string]any)
	if !ok {
		return v
	}

	if s, ok := av["S"]; ok {
		return s
	}

	if n, ok := av["N"]; ok {
		// DynamoDB Number is a decimal transmitted as a string; keep the exact
		// string (expr.Number) so values beyond float64 precision round-trip
		// losslessly. Parsing through float64 here corrupts large ids/counters.
		if s, ok := n.(string); ok {
			return expr.Number(s)
		}

		return n
	}

	if b, ok := av["BOOL"]; ok {
		return b
	}

	if _, ok := av["NULL"]; ok {
		return nil
	}

	if l, ok := av["L"]; ok {
		return unmarshalList(l)
	}

	if m, ok := av["M"]; ok {
		return unmarshalMap(m)
	}

	return unmarshalBinaryOrSet(av, v)
}

// unmarshalBinaryOrSet decodes the binary scalar (B) and the set types (SS/NS/BS),
// which the SDK sends as base64 (B/BS) or numeric strings (NS). An unknown
// shape returns the original value untouched.
func unmarshalBinaryOrSet(av map[string]any, v any) any {
	if b, ok := av["B"]; ok {
		return decodeBinary(b)
	}

	if ss, ok := av["SS"]; ok {
		return decodeStringSet(ss)
	}

	if ns, ok := av["NS"]; ok {
		return decodeNumberSet(ns)
	}

	if bs, ok := av["BS"]; ok {
		return decodeBinarySet(bs)
	}

	return v
}

func decodeBinary(v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}

	data, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return v
	}

	return data
}

func decodeStringSet(v any) any {
	list, ok := v.([]any)
	if !ok {
		return v
	}

	out := make(expr.StringSet, 0, len(list))

	for _, e := range list {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}

	return out
}

func decodeNumberSet(v any) any {
	list, ok := v.([]any)
	if !ok {
		return v
	}

	out := make(expr.NumberSet, 0, len(list))

	for _, e := range list {
		// DynamoDB transmits NS as an array of decimal strings; keep each element's
		// exact string (expr.Number) so large ids/high-precision decimals round-trip
		// losslessly. Parsing through float64 here corrupts values beyond 2^53.
		if s, ok := e.(string); ok {
			out = append(out, expr.Number(s))
		}
	}

	// Dedup by numeric value (union with an empty set) so equal forms such as
	// "1" and "1.0" collapse to one element, matching DynamoDB set semantics,
	// while values that differ beyond float64 precision are preserved distinct.
	deduped, _ := expr.UnionSets(nil, out)

	return deduped
}

func decodeBinarySet(v any) any {
	list, ok := v.([]any)
	if !ok {
		return v
	}

	out := make(expr.BinarySet, 0, len(list))

	for _, e := range list {
		if s, ok := e.(string); ok {
			if data, err := base64.StdEncoding.DecodeString(s); err == nil {
				out = append(out, data)
			}
		}
	}

	return out
}

func unmarshalList(v any) []any {
	list, ok := v.([]any)
	if !ok {
		return nil
	}

	result := make([]any, 0, len(list))

	for _, elem := range list {
		result = append(result, UnmarshalAttributeValue(elem))
	}

	return result
}

func unmarshalMap(v any) map[string]any {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}

	return UnmarshalItem(m)
}
