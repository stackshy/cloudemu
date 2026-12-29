package driver

import (
	"strconv"
	"strings"
	"time"
)

const (
	minDurationLen = 3
	day            = 24 * time.Hour
	week           = 7 * day
)

// ParseDuration parses the ISO 8601 durations Azure Monitor uses
// (P1D, PT5M, PT1H30M, PT30S). It reports false for anything else.
func ParseDuration(s string) (time.Duration, bool) {
	s = strings.ToUpper(s)
	if !strings.HasPrefix(s, "P") || len(s) < minDurationLen {
		return 0, false
	}

	datePart, timePart, _ := strings.Cut(s[1:], "T")

	total, ok := sumUnits(datePart, map[byte]time.Duration{'D': day, 'W': week})
	if !ok {
		return 0, false
	}

	t, ok := sumUnits(timePart, map[byte]time.Duration{'H': time.Hour, 'M': time.Minute, 'S': time.Second})
	if !ok {
		return 0, false
	}

	return total + t, total+t > 0
}

func sumUnits(s string, units map[byte]time.Duration) (time.Duration, bool) {
	var total time.Duration

	start := 0

	for i := 0; i < len(s); i++ {
		unit, isUnit := units[s[i]]
		if !isUnit {
			continue
		}

		n, err := strconv.Atoi(s[start:i])
		if err != nil || n < 0 {
			return 0, false
		}

		total += time.Duration(n) * unit
		start = i + 1
	}

	return total, start == len(s)
}
