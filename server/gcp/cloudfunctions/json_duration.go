package cloudfunctions

import (
	"math"
	"strconv"
	"strings"
)

// A google.protobuf.Duration in JSON is a string of seconds with an optional
// fraction and the suffix "s", such as "60s" or "1.500s".
const (
	typeDuration = "google.protobuf.Duration"

	maxDurationWholeDigits    = 12
	maxDurationFractionDigits = 9
)

func isDuration(s string) bool {
	number, hasSuffix := strings.CutSuffix(s, "s")
	whole, fraction, hasFraction := strings.Cut(strings.TrimPrefix(number, "-"), ".")

	return hasSuffix && isDigits(whole, maxDurationWholeDigits) &&
		(!hasFraction || isDigits(fraction, maxDurationFractionDigits))
}

// isDigits reports whether s is 1 to limit decimal digits.
func isDigits(s string, limit int) bool {
	return s != "" && len(s) <= limit && strings.Trim(s, "0123456789") == ""
}

// timeoutSeconds returns the whole seconds a Duration needs: a fraction counts
// as a second, away from zero. It is 0 for an unset one.
func timeoutSeconds(duration string) int {
	seconds, err := strconv.ParseFloat(strings.TrimSuffix(duration, "s"), 64)
	if err != nil {
		return 0
	}

	if seconds < 0 {
		return int(math.Floor(seconds))
	}

	return int(math.Ceil(seconds))
}
