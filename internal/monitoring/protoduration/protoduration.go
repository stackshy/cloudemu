// Package protoduration reads the proto3 JSON form of a duration.
package protoduration

import (
	"strings"
	"time"
)

const maxFracDigits = 9

// Parse reads a google.protobuf.Duration in its JSON form: decimal
// seconds with the suffix "s", an optional leading sign, no leading zero
// before another digit, and at most nine fractional digits, such as
// "60s", "+60s", ".5s", "1.s" or "1.5s".
func Parse(s string) (time.Duration, bool) {
	body, ok := strings.CutSuffix(s, "s")
	if !ok || !validSeconds(body) {
		return 0, false
	}

	d, err := time.ParseDuration(s)

	return d, err == nil
}

func validSeconds(s string) bool {
	if s != "" && (s[0] == '+' || s[0] == '-') {
		s = s[1:]
	}

	intPart, fracPart, hasDot := strings.Cut(s, ".")
	if !hasDot {
		return validInt(intPart)
	}

	if len(fracPart) > maxFracDigits || !allDigits(fracPart) {
		return false
	}

	if intPart == "" {
		return fracPart != ""
	}

	return validInt(intPart)
}

func validInt(s string) bool {
	if s == "" || (len(s) > 1 && s[0] == '0') {
		return false
	}

	return allDigits(s)
}

func allDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}

	return true
}
