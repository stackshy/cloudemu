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
	// fractionGroup is the number of digits a fraction is written in: 3, 6 or 9.
	fractionGroup = 3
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

// canonicalDuration writes a non-negative Duration as the protobuf JSON mapping
// does: with a fraction of 3, 6 or 9 digits, or none.
func canonicalDuration(duration string) string {
	whole, fraction, _ := strings.Cut(strings.TrimSuffix(duration, "s"), ".")

	if whole = strings.TrimLeft(whole, "0"); whole == "" {
		whole = "0"
	}

	if fraction = strings.TrimRight(fraction, "0"); fraction == "" {
		return whole + "s"
	}

	for len(fraction)%fractionGroup != 0 {
		fraction += "0"
	}

	return whole + "." + fraction + "s"
}
