package itemindex

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

// An order key encodes key attribute values so that comparing two encodings
// byte by byte orders them as the databases order the values: numbers by
// value, strings by their UTF-8 bytes and binaries by their bytes, both
// unsigned. Each value's encoding ends itself, so the encodings of a
// partition key and a sort key placed one after the other order by the first
// and then the second. Numbers sort before strings, strings before booleans
// (false first), and a missing value (a key an item lacks) after those.
const (
	tagNegative byte = 0x10
	tagZero     byte = 0x11
	tagPositive byte = 0x12
	tagString   byte = 0x20
	tagFalse    byte = 0x28
	tagTrue     byte = 0x29
	tagMissing  byte = 0x30
	tagBinary   byte = 0x40
	tagOther    byte = 0x50
)

// exponentBias shifts a number's decimal exponent into an unsigned 32-bit
// field; maxExponent bounds the exponents the field holds.
const (
	exponentBias = 1 << 31
	maxExponent  = 1 << 30
)

// Byte marks of the encoding. A zero byte of a string or binary is followed
// by zeroEscape, and the value ends with rawEnd, which sorts below an escaped
// zero byte. The digits of a positive number end with positiveEnd and those
// of a negative number with negativeEnd, so a longer positive number sorts
// higher and a longer negative one lower.
const (
	zeroEscape  byte = 0xff
	rawEnd           = "\x00\x01"
	positiveEnd byte = 0x00
	negativeEnd byte = 0xff
)

// Key returns the order key of vals, in order: numbers, strings, booleans,
// binaries, or nil for a missing value. A value of any other type encodes
// after binaries, by its formatted text, so the order stays total.
func Key(vals ...any) string {
	var b []byte
	for _, v := range vals {
		b = appendKey(b, v)
	}

	return string(b)
}

func appendKey(b []byte, v any) []byte {
	switch t := v.(type) {
	case nil:
		return append(b, tagMissing)
	case bool:
		if t {
			return append(b, tagTrue)
		}

		return append(b, tagFalse)
	case string:
		return appendEscaped(append(b, tagString), []byte(t))
	case []byte:
		return appendEscaped(append(b, tagBinary), t)
	}

	if s, ok := numberText(v); ok {
		if out, ok := appendNumber(b, s); ok {
			return out
		}
	}

	return appendEscaped(append(b, tagOther), []byte(fmt.Sprintf("%v", v)))
}

// appendEscaped appends raw bytes so that no encoding is a prefix of a
// longer one: a zero byte becomes 0x00 0xFF and the value ends with 0x00
// 0x01, which sorts below every escaped byte.
func appendEscaped(b, raw []byte) []byte {
	for _, c := range raw {
		b = append(b, c)
		if c == 0 {
			b = append(b, zeroEscape)
		}
	}

	return append(b, rawEnd...)
}

// numberText returns the decimal text of a number: an expr.Number as it is,
// a Go number formatted exactly. Other types report false.
func numberText(v any) (string, bool) {
	switch n := v.(type) {
	case expr.Number:
		return string(n), true
	case json.Number:
		return n.String(), true
	case float64:
		return strconv.FormatFloat(n, 'g', -1, 64), true
	case float32:
		return strconv.FormatFloat(float64(n), 'g', -1, 32), true
	case int, int32, int64, uint, uint32, uint64:
		return fmt.Sprint(n), true
	}

	return "", false
}

// appendNumber appends a decimal number as 0.d1d2...dn x 10^e: a sign tag,
// then for a positive number the biased exponent and the digits ended by
// 0x00, and for a negative one both inverted and the digits ended by 0xFF,
// so a larger magnitude sorts lower. Zero is the tag alone. Text that is not
// a decimal number reports false.
func appendNumber(b []byte, s string) ([]byte, bool) {
	neg, digits, exp, ok := decimalParts(s)
	if !ok {
		return b, false
	}

	if len(digits) == 0 {
		return append(b, tagZero), true
	}

	if !neg {
		b = binary.BigEndian.AppendUint32(append(b, tagPositive), uint32(exponentBias+exp)) //nolint:gosec // |exp| <= maxExponent
		b = append(b, digits...)

		return append(b, positiveEnd), true
	}

	b = binary.BigEndian.AppendUint32(append(b, tagNegative), uint32(exponentBias-exp)) //nolint:gosec // |exp| <= maxExponent
	for _, d := range digits {
		b = append(b, '0'+'9'-d)
	}

	return append(b, negativeEnd), true
}

// decimalParts splits decimal text into its sign, its significant digits
// (no leading or trailing zeros; none for zero) and the exponent e that
// makes the value 0.digits x 10^e, which stays within maxExponent.
func decimalParts(s string) (neg bool, digits []byte, exp int64, ok bool) {
	neg, s = cutSign(s)

	mantissa, e10, ok := cutExponent(s)
	if !ok {
		return false, nil, 0, false
	}

	whole, frac, _ := strings.Cut(mantissa, ".")
	if whole+frac == "" || strings.Trim(whole+frac, "0123456789") != "" {
		return false, nil, 0, false
	}

	digits, point := significant(whole+frac, int64(len(whole)))

	exp = point + e10
	if len(digits) > 0 && (exp < -maxExponent || exp > maxExponent) {
		return false, nil, 0, false
	}

	return neg, digits, exp, true
}

// cutSign removes a leading sign and reports whether it was a minus.
func cutSign(s string) (neg bool, rest string) {
	switch {
	case strings.HasPrefix(s, "-"):
		return true, s[1:]
	case strings.HasPrefix(s, "+"):
		return false, s[1:]
	}

	return false, s
}

// cutExponent splits off a decimal exponent ("e" or "E" and an integer
// within maxExponent).
func cutExponent(s string) (mantissa string, e10 int64, ok bool) {
	mantissa, power, hasPower := strings.Cut(strings.ToLower(s), "e")
	if !hasPower {
		return mantissa, 0, true
	}

	p, err := strconv.ParseInt(power, 10, 64)
	if err != nil || p < -maxExponent || p > maxExponent {
		return "", 0, false
	}

	return mantissa, p, true
}

// significant trims the leading and trailing zeros of a digit string whose
// decimal point follows digit number point, and moves the point to match.
func significant(all string, point int64) (digits []byte, at int64) {
	for all != "" && all[0] == '0' {
		all, point = all[1:], point-1
	}

	return []byte(strings.TrimRight(all, "0")), point
}
