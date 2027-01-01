package asl

import (
	"crypto/md5"  //nolint:gosec // States.Hash must offer MD5 for parity with AWS.
	"crypto/sha1" //nolint:gosec // States.Hash must offer SHA-1 for parity with AWS.
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"hash"
	"math"
	"math/rand"
	"reflect"
	"strings"
)

// Intrinsic limits documented by AWS.
const (
	maxArrayRange     = 1000
	maxHashInput      = 10000
	maxBase64Input    = 10000
	argsTwo           = 2
	argsThree         = 3
	maxExactInt       = 1 << 53
	intrinsicMathMin  = math.MinInt32
	intrinsicMathMax  = math.MaxInt32
	jsonMergeShallowN = 3
)

type intrinsicFn func(args []any) (any, error)

// intrinsicError is an intrinsic argument failure; it surfaces to the state
// machine as States.IntrinsicFailure.
type intrinsicError string

func (e intrinsicError) Error() string { return string(e) }

func intrinsicErrf(format string, args ...any) error {
	return intrinsicError(fmt.Sprintf(format, args...))
}

// intrinsicTable maps an intrinsic name to its implementation.
func intrinsicTable() map[string]intrinsicFn {
	return map[string]intrinsicFn{
		"States.Format":         intrinsicFormat,
		"States.Array":          func(a []any) (any, error) { return a, nil },
		"States.ArrayGetItem":   intrinsicArrayGetItem,
		"States.ArrayPartition": intrinsicArrayPartition,
		"States.ArrayContains":  intrinsicArrayContains,
		"States.ArrayRange":     intrinsicArrayRange,
		"States.ArrayLength":    intrinsicArrayLength,
		"States.ArrayUnique":    intrinsicArrayUnique,
		"States.Base64Encode":   intrinsicBase64Encode,
		"States.Base64Decode":   intrinsicBase64Decode,
		"States.Hash":           intrinsicHash,
		"States.JsonMerge":      intrinsicJSONMerge,
		"States.StringToJson":   intrinsicStringToJSON,
		"States.JsonToString":   intrinsicJSONToString,
		"States.MathRandom":     intrinsicMathRandom,
		"States.MathAdd":        intrinsicMathAdd,
		"States.StringSplit":    intrinsicStringSplit,
		"States.UUID":           func([]any) (any, error) { return newUUID(), nil },
	}
}

func wantArgs(name string, args []any, n int) error {
	if len(args) != n {
		return intrinsicErrf("%s takes %d argument(s), got %d", name, n, len(args))
	}

	return nil
}

func argArray(name string, v any) ([]any, error) {
	arr, ok := v.([]any)
	if !ok {
		return nil, intrinsicErrf("%s: the first argument must be an array", name)
	}

	return arr, nil
}

func argString(name string, v any) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", intrinsicErrf("%s: argument must be a string", name)
	}

	return s, nil
}

func argInt(name string, v any) (int, error) {
	f, ok := toFloat(v)
	if !ok {
		return 0, intrinsicErrf("%s: argument must be a number", name)
	}

	// Reject what a float64 cannot hold exactly, so that callers can add and
	// subtract the result without overflow. The negated form also rejects NaN.
	if !(math.Abs(f) <= maxExactInt) {
		return 0, intrinsicErrf("%s: argument %v is out of range", name, f)
	}

	return int(math.Round(f)), nil
}

func intrinsicArrayPartition(args []any) (any, error) {
	if err := wantArgs("States.ArrayPartition", args, argsTwo); err != nil {
		return nil, err
	}

	arr, err := argArray("States.ArrayPartition", args[0])
	if err != nil {
		return nil, err
	}

	size, err := argInt("States.ArrayPartition", args[1])
	if err != nil || size <= 0 {
		return nil, intrinsicErrf("States.ArrayPartition: chunk size must be a positive integer")
	}

	out := make([]any, 0, (len(arr)+size-1)/size)

	for i := 0; i < len(arr); i += size {
		end := min(i+size, len(arr))
		out = append(out, append([]any(nil), arr[i:end]...))
	}

	return out, nil
}

func intrinsicArrayContains(args []any) (any, error) {
	if err := wantArgs("States.ArrayContains", args, argsTwo); err != nil {
		return nil, err
	}

	arr, err := argArray("States.ArrayContains", args[0])
	if err != nil {
		return nil, err
	}

	for _, e := range arr {
		if reflect.DeepEqual(e, args[1]) {
			return true, nil
		}
	}

	return false, nil
}

func intrinsicArrayRange(args []any) (any, error) {
	if err := wantArgs("States.ArrayRange", args, argsThree); err != nil {
		return nil, err
	}

	first, e1 := argInt("States.ArrayRange", args[0])
	last, e2 := argInt("States.ArrayRange", args[1])
	step, e3 := argInt("States.ArrayRange", args[2])

	if e1 != nil || e2 != nil || e3 != nil || step == 0 {
		return nil, intrinsicErrf("States.ArrayRange: first, last and a non-zero step must be integers")
	}

	return rangeItems(first, last, step)
}

// rangeItems expands first..last (inclusive) by step, capped at maxArrayRange.
func rangeItems(first, last, step int) (any, error) {
	out := []any{}

	for v := first; inRange(v, last, step); v += step {
		if len(out) >= maxArrayRange {
			return nil, intrinsicErrf("States.ArrayRange: result exceeds %d items", maxArrayRange)
		}

		out = append(out, float64(v))
	}

	return out, nil
}

func inRange(v, last, step int) bool {
	if step > 0 {
		return v <= last
	}

	return v >= last
}

func intrinsicArrayLength(args []any) (any, error) {
	if err := wantArgs("States.ArrayLength", args, 1); err != nil {
		return nil, err
	}

	arr, err := argArray("States.ArrayLength", args[0])
	if err != nil {
		return nil, err
	}

	return float64(len(arr)), nil
}

func intrinsicArrayUnique(args []any) (any, error) {
	if err := wantArgs("States.ArrayUnique", args, 1); err != nil {
		return nil, err
	}

	arr, err := argArray("States.ArrayUnique", args[0])
	if err != nil {
		return nil, err
	}

	seen := make(map[string]bool, len(arr))
	out := make([]any, 0, len(arr))

	for _, e := range arr {
		k := toJSON(e)
		if !seen[k] {
			seen[k] = true

			out = append(out, e)
		}
	}

	return out, nil
}

func intrinsicBase64Encode(args []any) (any, error) {
	s, err := singleString("States.Base64Encode", args, maxBase64Input)
	if err != nil {
		return nil, err
	}

	return base64.StdEncoding.EncodeToString([]byte(s)), nil
}

func intrinsicBase64Decode(args []any) (any, error) {
	s, err := singleString("States.Base64Decode", args, maxBase64Input)
	if err != nil {
		return nil, err
	}

	b, derr := base64.StdEncoding.DecodeString(s)
	if derr != nil {
		return nil, intrinsicErrf("States.Base64Decode: %v", derr)
	}

	return string(b), nil
}

func singleString(name string, args []any, limit int) (string, error) {
	if err := wantArgs(name, args, 1); err != nil {
		return "", err
	}

	s, err := argString(name, args[0])
	if err != nil {
		return "", err
	}

	if len(s) > limit {
		return "", intrinsicErrf("%s: input exceeds %d characters", name, limit)
	}

	return s, nil
}

func intrinsicHash(args []any) (any, error) {
	if err := wantArgs("States.Hash", args, argsTwo); err != nil {
		return nil, err
	}

	data, err := argString("States.Hash", args[0])
	if err != nil {
		return nil, err
	}

	algo, err := argString("States.Hash", args[1])
	if err != nil {
		return nil, err
	}

	if len(data) > maxHashInput {
		return nil, intrinsicErrf("States.Hash: input exceeds %d characters", maxHashInput)
	}

	var h hash.Hash

	switch strings.ToUpper(algo) {
	case "MD5":
		h = md5.New() //nolint:gosec // see import.
	case "SHA-1":
		h = sha1.New() //nolint:gosec // see import.
	case "SHA-256":
		h = sha256.New()
	case "SHA-384":
		h = sha512.New384()
	case "SHA-512":
		h = sha512.New()
	default:
		return nil, intrinsicErrf("States.Hash: unsupported algorithm %q", algo)
	}

	_, _ = h.Write([]byte(data))

	return hex.EncodeToString(h.Sum(nil)), nil
}

func intrinsicJSONMerge(args []any) (any, error) {
	if err := wantArgs("States.JsonMerge", args, jsonMergeShallowN); err != nil {
		return nil, err
	}

	a, okA := args[0].(map[string]any)
	b, okB := args[1].(map[string]any)

	if !okA || !okB {
		return nil, intrinsicErrf("States.JsonMerge: the first two arguments must be JSON objects")
	}

	if deep, _ := args[2].(bool); deep || args[2] == nil {
		return nil, intrinsicErrf("States.JsonMerge: only shallow merging (third argument false) is supported")
	}

	out := make(map[string]any, len(a)+len(b))
	for k, v := range a {
		out[k] = v
	}

	for k, v := range b {
		out[k] = v
	}

	return out, nil
}

func intrinsicMathRandom(args []any) (any, error) {
	if len(args) != argsTwo && len(args) != argsThree {
		return nil, intrinsicErrf("States.MathRandom takes a start, an end and an optional seed")
	}

	start, e1 := argInt("States.MathRandom", args[0])
	end, e2 := argInt("States.MathRandom", args[1])

	if e1 != nil || e2 != nil || end <= start {
		return nil, intrinsicErrf("States.MathRandom: start must be below end")
	}

	r := rand.New(rand.NewSource(rand.Int63())) //nolint:gosec // documented as not cryptographically secure.

	if len(args) == argsThree {
		seed, err := argInt("States.MathRandom", args[2])
		if err != nil {
			return nil, err
		}

		r = rand.New(rand.NewSource(int64(seed))) //nolint:gosec // documented as not cryptographically secure.
	}

	return float64(start + r.Intn(end-start)), nil
}

func intrinsicMathAdd(args []any) (any, error) {
	if err := wantArgs("States.MathAdd", args, argsTwo); err != nil {
		return nil, err
	}

	a, e1 := argInt("States.MathAdd", args[0])
	b, e2 := argInt("States.MathAdd", args[1])

	if e1 != nil || e2 != nil {
		return nil, intrinsicErrf("States.MathAdd: both arguments must be integers")
	}

	for _, v := range []int{a, b} {
		if v < intrinsicMathMin || v > intrinsicMathMax {
			return nil, intrinsicErrf("States.MathAdd: operand %d is outside the 32-bit integer range", v)
		}
	}

	return float64(a + b), nil
}

func intrinsicStringSplit(args []any) (any, error) {
	if err := wantArgs("States.StringSplit", args, argsTwo); err != nil {
		return nil, err
	}

	s, err := argString("States.StringSplit", args[0])
	if err != nil {
		return nil, err
	}

	delims, err := argString("States.StringSplit", args[1])
	if err != nil {
		return nil, err
	}

	parts := strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(delims, r) })

	out := make([]any, len(parts))
	for i, p := range parts {
		out[i] = p
	}

	return out, nil
}
