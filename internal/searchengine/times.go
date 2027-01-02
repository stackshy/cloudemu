package searchengine

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const day = 24 * time.Hour

var (
	minusOne = regexp.MustCompile(`^-0*1$`)
	zero     = regexp.MustCompile(`^0+$`)
)

// parseTime reads a time value such as "5s" the way OpenSearch does
// (TimeValue.parseTimeValue): name is the setting or parameter that holds it.
// Only 0 and -1, which is in milliseconds, need no unit. A time that does not
// fit a Duration is the longest one.
func parseTime(name, s string) (time.Duration, error) {
	lower := strings.ToLower(strings.TrimSpace(s))

	// The first unit that fits counts, so the longer ones come first.
	for _, u := range []struct {
		suffix string
		size   time.Duration
	}{
		{"nanos", time.Nanosecond}, {"micros", time.Microsecond}, {"ms", time.Millisecond}, {"s", time.Second},
		{"m", time.Minute}, {"h", time.Hour}, {"d", day},
	} {
		// "M" would be months, so the case of this one matters.
		if u.suffix == "m" && !strings.HasSuffix(s, u.suffix) {
			continue
		}

		if count, ok := strings.CutSuffix(lower, u.suffix); ok {
			return timeOf(name, s, strings.TrimSpace(count), u.size)
		}
	}

	switch {
	case minusOne.MatchString(lower):
		return -time.Millisecond, nil
	case zero.MatchString(lower):
		return 0, nil
	default:
		return 0, illegal("failed to parse setting [%s] with value [%s] as a time value: unit is missing or unrecognized", name, s)
	}
}

// timeOf is count units of a time value s.
func timeOf(name, s, count string, unit time.Duration) (time.Duration, error) {
	n, err := strconv.ParseInt(count, 10, 64)
	if err != nil {
		if _, ferr := strconv.ParseFloat(count, 64); ferr == nil {
			return 0, illegal("failed to parse [%s], fractional time values are not supported", s)
		}

		return 0, illegal("failed to parse [%s]", s)
	}

	switch {
	case n < -1:
		return 0, illegal("failed to parse setting [%s] with value [%s] as a time value: negative durations are not supported", name, s)
	case n > math.MaxInt64/int64(unit):
		return math.MaxInt64, nil
	default:
		return time.Duration(n) * unit, nil
	}
}
