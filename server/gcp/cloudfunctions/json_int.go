package cloudfunctions

import (
	"encoding/json"
	"math/big"
	"reflect"
	"strconv"
	"strings"
)

// int32Field and int64Field decode the integers of a request body. The protobuf
// JSON mapping accepts a number or a string for both. It writes an int32 as a
// number and an int64 as a decimal string.
type (
	int32Field int
	int64Field int64
)

const (
	int32Bits = 32
	int64Bits = 64
)

// UnmarshalJSON accepts 512 and "512".
func (n *int32Field) UnmarshalJSON(b []byte) error {
	v, err := parseJSONInt(b, int32Bits, reflect.TypeFor[int32]())
	if err != nil {
		return err
	}

	*n = int32Field(v)

	return nil
}

// UnmarshalJSON accepts 512 and "512".
func (n *int64Field) UnmarshalJSON(b []byte) error {
	v, err := parseJSONInt(b, int64Bits, reflect.TypeFor[int64]())
	if err != nil {
		return err
	}

	*n = int64Field(v)

	return nil
}

// MarshalJSON writes the value as a decimal string.
func (n int64Field) MarshalJSON() ([]byte, error) {
	return []byte(strconv.Quote(strconv.FormatInt(int64(n), 10))), nil
}

// maxNumberSize bounds the length and the exponent of a number. No 64-bit
// integer needs more.
const maxNumberSize = 64

func boundedNumber(s string) bool {
	if len(s) > maxNumberSize {
		return false
	}

	i := strings.IndexAny(s, "eE")
	if i < 0 {
		return true
	}

	exp, err := strconv.Atoi(s[i+1:])

	return err == nil && exp >= -maxNumberSize && exp <= maxNumberSize
}

// parseJSONInt reads an integer of the given size from a JSON number or string.
// Like the protobuf mapping it takes any notation of an integral value, such as
// 5.0 or 1e3, and reads null as the zero value. The error carries the Go type
// so the decoder can name the field.
func parseJSONInt(b []byte, bits int, typ reflect.Type) (int64, error) {
	invalid := &json.UnmarshalTypeError{Value: "value " + string(b), Type: typ}

	// A json.Number decodes from a number and from a string that holds one.
	var n json.Number
	if json.Unmarshal(b, &n) != nil {
		return 0, invalid
	}

	if n == "" {
		return 0, nil
	}

	if v, err := strconv.ParseInt(n.String(), 10, bits); err == nil {
		return v, nil
	}

	v, ok := exactInt(n.String(), bits)
	if !ok {
		return 0, invalid
	}

	return v, nil
}

// exactInt reads any notation of an integral value that fits the given size.
func exactInt(s string, bits int) (int64, bool) {
	// The size is bounded first: parsing a huge number or exponent is expensive.
	if !boundedNumber(s) {
		return 0, false
	}

	// A big.Rat holds every decimal and exponent form exactly; a float64 would
	// round before the checks.
	r, ok := new(big.Rat).SetString(s)
	if !ok || !r.IsInt() || !r.Num().IsInt64() {
		return 0, false
	}

	v := r.Num().Int64()
	if bits < int64Bits && (v < -1<<(bits-1) || v >= 1<<(bits-1)) {
		return 0, false
	}

	return v, true
}
