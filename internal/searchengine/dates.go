package searchengine

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Date formats handled by name.
const (
	formatISO         = "strict_date_optional_time"
	formatEpochMillis = "epoch_millis"
	formatEpochSecond = "epoch_second"
	formatSeparator   = "||"

	// defaultDateFormat is the format of a date field that names none.
	defaultDateFormat = formatISO + formatSeparator + formatEpochMillis
	// slashDateFormat is the format dynamic mapping gives a yyyy/MM/dd string.
	slashDateFormat = "yyyy/MM/dd HH:mm:ss||yyyy/MM/dd||epoch_millis"
)

var isoDate = regexp.MustCompile(`^(\d{4})(?:-(\d{2})(?:-(\d{2}))?)?` +
	`(?:T(\d{2})(?::(\d{2})(?::(\d{2})(?:[.,](\d{1,9}))?)?)?(Z|[+-]\d{2}:?(?:\d{2})?)?)?$`)

// period is a parsed date: the first instant it names and the first instant
// after it. Only a missing time of day widens it: a missing month or day is the
// first one, so "2024" covers January 1, as in OpenSearch.
type period struct{ start, end time.Time }

// dateLayout returns the Go layout of a supported Java date pattern and the
// precision it parses to.
func dateLayout(format string) (layout string, unit byte, ok bool) {
	switch format {
	case "yyyy-MM-dd", "strict_date", "date", "strict_year_month_day", "year_month_day":
		return time.DateOnly, 'd', true
	case "yyyy/MM/dd":
		return "2006/01/02", 'd', true
	case "MM/dd/yyyy":
		return "01/02/2006", 'd', true
	case "dd/MM/yyyy":
		return "02/01/2006", 'd', true
	case "yyyyMMdd", "basic_date":
		return "20060102", 'd', true
	default:
		return dateTimeLayout(format)
	}
}

// dateTimeLayout is dateLayout for the patterns with a time of day.
func dateTimeLayout(format string) (layout string, unit byte, ok bool) {
	switch format {
	case "yyyy-MM-dd HH:mm:ss":
		return time.DateTime, 's', true
	case "yyyy/MM/dd HH:mm:ss":
		return "2006/01/02 15:04:05", 's', true
	case "yyyy-MM-dd'T'HH:mm:ss":
		return layoutISOSeconds, 's', true
	case "yyyy-MM-dd'T'HH:mm:ssZ":
		return "2006-01-02T15:04:05Z0700", 's', true
	case "yyyy-MM-dd HH:mm:ss.SSS":
		return "2006-01-02 15:04:05.000", 'S', true
	case "yyyy-MM-dd'T'HH:mm:ss.SSSZ":
		return "2006-01-02T15:04:05.000Z0700", 'S', true
	default:
		return "", 0, false
	}
}

// unsupportedDateFormat returns the first format of a "||" list the engine
// cannot parse, or "".
func unsupportedDateFormat(formats string) string {
	for f := range strings.SplitSeq(formats, formatSeparator) {
		switch f {
		case formatISO, formatOptionalTime, formatEpochMillis, formatEpochSecond:
			continue
		}

		if _, _, ok := dateLayout(f); !ok {
			return f
		}
	}

	return ""
}

// parseDate parses s with the first of the "||"-separated formats that
// accepts it.
func parseDate(s, formats string) (period, bool) {
	for f := range strings.SplitSeq(formats, formatSeparator) {
		if p, ok := parseDateFormat(s, f); ok {
			return p, inMillis(p.start)
		}
	}

	return period{}, false
}

func parseDateFormat(s, format string) (period, bool) {
	switch format {
	case formatISO, formatOptionalTime:
		return parseISO(s)
	case formatEpochMillis, formatEpochSecond:
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return period{}, false
		}

		if format == formatEpochSecond {
			t := time.Unix(n, 0).UTC()

			return period{t, t.Add(time.Second)}, true
		}

		t := time.UnixMilli(n).UTC()

		return period{t, t.Add(time.Millisecond)}, true
	}

	layout, unit, ok := dateLayout(format)
	if !ok {
		return period{}, false
	}

	t, err := time.Parse(layout, s)
	if err != nil {
		return period{}, false
	}

	t = t.UTC()

	return period{t, addUnit(t, 1, unit)}, true
}

// parseISO parses strict_date_optional_time.
func parseISO(s string) (period, bool) {
	m := isoDate.FindStringSubmatch(s)
	if m == nil {
		return period{}, false
	}

	const (
		month = 2 + iota
		day
		hour
		minute
		second
		fraction
		zone
	)

	// unit is the finest component present; the coarsest missing one sets it.
	unit := byte('S')

	pick := func(i int, def string, precision byte) string {
		if m[i] != "" {
			return m[i]
		}

		if unit == 'S' {
			unit = precision
		}

		return def
	}

	text := m[1] + "-" + pick(month, "01", 'd') + "-" + pick(day, "01", 'd') + "T" +
		pick(hour, "00", 'd') + ":" + pick(minute, "00", 'h') + ":" + pick(second, "00", 'm')

	if m[fraction] == "" {
		pick(fraction, "", 's')
	} else {
		text += "." + m[fraction]
	}

	t, ok := parseWithZone(text, m[zone])
	if !ok {
		return period{}, false
	}

	return period{t, addUnit(t, 1, unit)}, true
}

// parseWithZone parses an ISO local date-time in the zone suffix ("" is UTC).
func parseWithZone(text, zone string) (time.Time, bool) {
	layout := layoutISOSeconds

	switch {
	case zone == "" || zone == "Z":
		zone = ""
	case strings.Contains(zone, ":"):
		layout += "-07:00"
	case len(zone) == len("+00"):
		layout += "-07"
	default:
		layout += "-0700"
	}

	t, err := time.Parse(layout, text+zone)

	return t.UTC(), err == nil
}

// maxMillisSeconds is the last second whose milliseconds fit in an int64.
const maxMillisSeconds = math.MaxInt64/1000 - 1

// inMillis reports whether t can be given in epoch milliseconds.
func inMillis(t time.Time) bool {
	return t.Unix() <= maxMillisSeconds && t.Unix() >= -maxMillisSeconds
}

// addMonths adds n months to t. A day the month does not have becomes its last
// one: January 31 plus one month is the end of February.
func addMonths(t time.Time, n int) time.Time {
	first := t.AddDate(0, 0, 1-t.Day()).AddDate(0, n, 0)
	last := first.AddDate(0, 1, -1).Day()

	return first.AddDate(0, 0, min(t.Day(), last)-1)
}

// addSeconds adds seconds that a time.Duration may not hold.
func addSeconds(t time.Time, n int, unit time.Duration) time.Time {
	return time.Unix(t.Unix()+int64(n)*int64(unit/time.Second), int64(t.Nanosecond())).UTC()
}

// addUnit adds n of a date-math unit to t.
func addUnit(t time.Time, n int, unit byte) time.Time {
	const (
		daysPerWeek   = 7
		monthsPerYear = 12
	)

	switch unit {
	case 'y':
		return addMonths(t, monthsPerYear*n)
	case 'M':
		return addMonths(t, n)
	case 'w':
		return t.AddDate(0, 0, daysPerWeek*n)
	case 'd':
		return t.AddDate(0, 0, n)
	case 'h', 'H':
		return addSeconds(t, n, time.Hour)
	case 'm':
		return addSeconds(t, n, time.Minute)
	case 's':
		return addSeconds(t, n, time.Second)
	default:
		return t.Add(time.Duration(n) * time.Millisecond)
	}
}

// floorUnit rounds t down to a date-math unit.
func floorUnit(t time.Time, unit byte) time.Time {
	y, mo, d := t.Date()

	const daysPerWeek = 7

	switch unit {
	case 'y':
		return time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC)
	case 'M':
		return time.Date(y, mo, 1, 0, 0, 0, 0, time.UTC)
	case 'w':
		// ISO weeks start on Monday.
		return time.Date(y, mo, d-(int(t.Weekday())+daysPerWeek-1)%daysPerWeek, 0, 0, 0, 0, time.UTC)
	case 'd':
		return time.Date(y, mo, d, 0, 0, 0, 0, time.UTC)
	case 'h', 'H':
		return t.Truncate(time.Hour)
	case 'm':
		return t.Truncate(time.Minute)
	default:
		return t.Truncate(time.Second)
	}
}

const dateMathUnits = "yMwdhHms"

// resolveDate evaluates a date or date-math expression ("now-1d/d",
// "2024-01-01||+1M") to epoch milliseconds. roundUp picks the last millisecond
// of a rounded date, or of a date without a time that has no "||" after it, as
// gt and lte bounds do; otherwise the first.
func resolveDate(expr, formats string, now time.Time, roundUp bool) (int64, bool) {
	if ops, ok := strings.CutPrefix(expr, "now"); ok {
		return applyDateMath(now.UTC().Truncate(time.Millisecond), ops, roundUp)
	}

	base, ops, anchor := strings.Cut(expr, formatSeparator)

	p, ok := parseDate(base, formats)

	switch {
	case !ok:
		return 0, false
	case roundUp && !anchor:
		return p.end.UnixMilli() - 1, true
	default:
		return applyDateMath(p.start, ops, roundUp)
	}
}

// applyDateMath applies steps such as "+1M/d" to t. Only a "/" step rounds up.
func applyDateMath(t time.Time, ops string, roundUp bool) (int64, bool) {
	for ops != "" {
		op := ops[0]
		digits := 1

		for op != '/' && digits < len(ops) && ops[digits] >= '0' && ops[digits] <= '9' {
			digits++
		}

		if digits >= len(ops) || !strings.ContainsRune(dateMathUnits, rune(ops[digits])) {
			return 0, false
		}

		unit, count := ops[digits], ops[1:digits]

		var ok bool
		if t, ok = dateMathStep(t, op, count, unit, roundUp); !ok {
			return 0, false
		}

		ops = ops[digits+1:]
	}

	return t.UnixMilli(), true
}

// dateMathStep applies one "+1d", "-1d" or "/d" step.
func dateMathStep(t time.Time, op byte, count string, unit byte, roundUp bool) (time.Time, bool) {
	n := 1

	if count != "" {
		v, err := strconv.ParseInt(count, 10, 32)
		if err != nil {
			return t, false
		}

		n = int(v)
	}

	switch op {
	case '+':
		t = addUnit(t, n, unit)

		return t, inMillis(t)
	case '-':
		t = addUnit(t, -n, unit)

		return t, inMillis(t)
	case '/':
		if n != 1 {
			return t, false // rounding takes a single unit
		}

		t = floorUnit(t, unit)
		if roundUp {
			t = addUnit(t, 1, unit).Add(-time.Millisecond)
		}

		return t, true
	default:
		return t, false
	}
}
