package dynamodb

import (
	"bytes"
	"encoding/base64"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

// DynamoDB Number limits: up to 38 significant digits, with the magnitude of a
// non-zero value between 1E-130 and 9.9999999999999999999999999999999999999E+125.
const (
	maxNumberDigits   = 38
	maxNumberExponent = 125
	minNumberExponent = -130
	// exponentClamp stands in for an exponent too large to parse; it is far
	// outside the Number range in either direction.
	exponentClamp = 1 << 20
)

const invalidParameter = "One or more parameter values were invalid: "

// numberPattern captures sign, integer digits, fraction digits and exponent.
var numberPattern = regexp.MustCompile(`^([+-]?)(\d*)(?:\.(\d*))?(?:[eE]([+-]?\d+))?$`)

func errValidation(format string, args ...any) error {
	return cerrors.Newf(cerrors.InvalidArgument, format, args...)
}

// normalizeItem validates every attribute value of item the way DynamoDB does on
// input and returns a copy with numbers in their canonical form. A nil item
// stays nil.
func normalizeItem(item map[string]any) (map[string]any, error) {
	if item == nil {
		return nil, nil
	}

	out := make(map[string]any, len(item))

	for _, name := range slices.Sorted(maps.Keys(item)) {
		v, err := normalizeValue(item[name])
		if err != nil {
			return nil, err
		}

		out[name] = v
	}

	return out, nil
}

// normalizeExprValues is normalizeItem for ExpressionAttributeValues, whose
// errors name the offending placeholder.
func normalizeExprValues(values map[string]any) (map[string]any, error) {
	if values == nil {
		return nil, nil
	}

	out := make(map[string]any, len(values))

	for _, name := range slices.Sorted(maps.Keys(values)) {
		v, err := normalizeValue(values[name])
		if err != nil {
			return nil, errValidation("ExpressionAttributeValues contains invalid value: %s for key %s",
				cerrors.Message(err), name)
		}

		out[name] = v
	}

	return out, nil
}

func normalizeValue(v any) (any, error) {
	switch t := v.(type) {
	case expr.Number:
		return normalizeNumber(t)
	case float64:
		return t, checkFloat(t)
	case []any:
		return normalizeList(t)
	case map[string]any:
		return normalizeItem(t)
	default:
		return normalizeSet(v)
	}
}

func normalizeList(list []any) ([]any, error) {
	out := make([]any, len(list))

	for i := range list {
		v, err := normalizeValue(list[i])
		if err != nil {
			return nil, err
		}

		out[i] = v
	}

	return out, nil
}

// normalizeSet validates the set types: a set may not be empty or hold the same
// element twice. Any other value is returned unchanged.
func normalizeSet(v any) (any, error) {
	switch s := v.(type) {
	case expr.StringSet:
		return s, checkStringSet(s)
	case expr.NumberSet:
		return normalizeNumberSet(s)
	case expr.BinarySet:
		return s, checkBinarySet(s)
	default:
		return v, nil
	}
}

func checkStringSet(s expr.StringSet) error {
	if len(s) == 0 {
		return errValidation(invalidParameter + "An string set  may not be empty")
	}

	seen := make(map[string]struct{}, len(s))

	for _, e := range s {
		if _, dup := seen[e]; dup {
			return errValidation(invalidParameter+"Input collection [%s] contains duplicates.", strings.Join(s, ", "))
		}

		seen[e] = struct{}{}
	}

	return nil
}

func checkBinarySet(s expr.BinarySet) error {
	if len(s) == 0 {
		return errValidation(invalidParameter + "Binary sets should not be empty")
	}

	for i := range s {
		if slices.ContainsFunc(s[:i], func(e []byte) bool { return bytes.Equal(e, s[i]) }) {
			encoded := make([]string, len(s))
			for j, e := range s {
				encoded[j] = base64.StdEncoding.EncodeToString(e)
			}

			return errValidation(invalidParameter+"Input collection [%s]of type BS contains duplicates.",
				strings.Join(encoded, ", "))
		}
	}

	return nil
}

// normalizeNumberSet normalizes every element before looking for duplicates, so
// "1" and "1.0" are the same element.
func normalizeNumberSet(s expr.NumberSet) (expr.NumberSet, error) {
	if len(s) == 0 {
		return nil, errValidation(invalidParameter + "An number set  may not be empty")
	}

	out := make(expr.NumberSet, len(s))
	seen := make(map[expr.Number]struct{}, len(s))

	for i := range s {
		n, err := normalizeNumber(s[i])
		if err != nil {
			return nil, err
		}

		if _, dup := seen[n]; dup {
			return nil, errValidation("Input collection contains duplicates")
		}

		seen[n] = struct{}{}
		out[i] = n
	}

	return out, nil
}

// normalizeNumber validates a Number and returns it the way DynamoDB returns it:
// plain notation with leading and trailing zeros trimmed.
func normalizeNumber(n expr.Number) (expr.Number, error) {
	raw := string(n)
	if raw == "" {
		return "", errValidation("The parameter cannot be converted to a numeric value")
	}

	m := numberPattern.FindStringSubmatch(raw)
	if len(m) == 0 || m[2]+m[3] == "" {
		return "", errValidation("The parameter cannot be converted to a numeric value: %s", raw)
	}

	all := m[2] + m[3]
	unled := strings.TrimLeft(all, "0")
	digits := strings.TrimRight(unled, "0")

	if digits == "" {
		return "0", nil
	}

	// point is the number of significant digits left of the decimal point.
	point := len(m[2]) + parseExponent(m[4]) - (len(all) - len(unled))
	if err := checkNumberLimits(digits, point-1); err != nil {
		return "", err
	}

	sign := ""
	if m[1] == "-" {
		sign = "-"
	}

	return expr.Number(sign + plainDecimal(digits, point)), nil
}

func parseExponent(s string) int {
	if s == "" {
		return 0
	}

	e, err := strconv.Atoi(s)

	switch {
	case err == nil && e <= exponentClamp && e >= -exponentClamp:
		return e
	case strings.HasPrefix(s, "-"):
		return -exponentClamp
	default:
		return exponentClamp
	}
}

func checkNumberLimits(digits string, exponent int) error {
	if err := checkExponent(exponent); err != nil {
		return err
	}

	if len(digits) > maxNumberDigits {
		return errValidation("Attempting to store more than %d significant digits in a Number", maxNumberDigits)
	}

	return nil
}

func checkExponent(exponent int) error {
	if exponent > maxNumberExponent {
		return errValidation("Number overflow. Attempting to store a number with magnitude larger than supported range")
	}

	if exponent < minNumberExponent {
		return errValidation("Number underflow. Attempting to store a number with magnitude smaller than supported range")
	}

	return nil
}

func plainDecimal(digits string, point int) string {
	switch {
	case point <= 0:
		return "0." + strings.Repeat("0", -point) + digits
	case point >= len(digits):
		return digits + strings.Repeat("0", point-len(digits))
	default:
		return digits[:point] + "." + digits[point:]
	}
}

// checkFloat range-checks a float-typed number (typed API input or the result of
// update arithmetic).
func checkFloat(f float64) error {
	if math.IsNaN(f) {
		return errValidation("The parameter cannot be converted to a numeric value: NaN")
	}

	if f == 0 {
		return nil
	}

	if math.IsInf(f, 0) {
		return checkExponent(exponentClamp)
	}

	return checkExponent(int(math.Floor(math.Log10(math.Abs(f)))))
}

// checkArithmetic rejects an update whose SET/ADD arithmetic left the supported
// Number range. Only floats are inspected: request values are already validated
// and attributes the update did not touch are left alone.
func checkArithmetic(v any) error {
	switch t := v.(type) {
	case float64:
		return checkFloat(t)
	case []any:
		for _, e := range t {
			if err := checkArithmetic(e); err != nil {
				return err
			}
		}
	case map[string]any:
		for _, e := range t {
			if err := checkArithmetic(e); err != nil {
				return err
			}
		}
	}

	return nil
}

// numberSize is the item-size cost DynamoDB documents for a Number: one byte per
// two significant digits plus one. Zeros that only place the decimal point cost
// nothing.
func numberSize(n expr.Number) int {
	mantissa, _, _ := strings.Cut(strings.ToLower(string(n)), "e")
	digits := strings.Trim(strings.NewReplacer("-", "", "+", "", ".", "").Replace(mantissa), "0")

	return (len(digits)+1)/2 + 1
}

func numberSetSize(s expr.NumberSet) int {
	total := 0
	for _, n := range s {
		total += numberSize(n)
	}

	return total
}
