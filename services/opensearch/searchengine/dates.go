package searchengine

import (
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
// after it, so "2024" covers a whole year.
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
			return p, true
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

	text := m[1] + "-" + pick(month, "01", 'y') + "-" + pick(day, "01", 'M') + "T" +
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

// addUnit adds n of a date-math unit to t.
func addUnit(t time.Time, n int, unit byte) time.Time {
	const daysPerWeek = 7

	switch unit {
	case 'y':
		return t.AddDate(n, 0, 0)
	case 'M':
		return t.AddDate(0, n, 0)
	case 'w':
		return t.AddDate(0, 0, daysPerWeek*n)
	case 'd':
		return t.AddDate(0, 0, n)
	case 'h', 'H':
		return t.Add(time.Duration(n) * time.Hour)
	case 'm':
		return t.Add(time.Duration(n) * time.Minute)
	case 's':
		return t.Add(time.Duration(n) * time.Second)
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
// of a rounded or partial date, as gt and lte bounds do; otherwise the first.
func resolveDate(expr, formats string, now time.Time, roundUp bool) (int64, bool) {
	var (
		p    period
		math string
	)

	if rest, ok := strings.CutPrefix(expr, "now"); ok {
		now = now.UTC().Truncate(time.Millisecond)
		p, math = period{now, now.Add(time.Millisecond)}, rest
	} else {
		base, rest, found := strings.Cut(expr, formatSeparator)
		if !found {
			base, rest = expr, ""
		}

		if p, ok = parseDate(base, formats); !ok {
			return 0, false
		}

		math = rest
	}

	return applyDateMath(p, math, roundUp)
}

func applyDateMath(p period, math string, roundUp bool) (int64, bool) {
	t := p.start
	if roundUp {
		t = p.end.Add(-time.Millisecond)
	}

	for math != "" {
		op := math[0]
		digits := 1

		for op != '/' && digits < len(math) && math[digits] >= '0' && math[digits] <= '9' {
			digits++
		}

		if digits >= len(math) || !strings.ContainsRune(dateMathUnits, rune(math[digits])) {
			return 0, false
		}

		unit, count := math[digits], math[1:digits]

		var ok bool
		if t, ok = dateMathStep(t, op, count, unit, roundUp); !ok {
			return 0, false
		}

		math = math[digits+1:]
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
		return addUnit(t, n, unit), true
	case '-':
		return addUnit(t, -n, unit), true
	case '/':
		t = floorUnit(t, unit)
		if roundUp {
			t = addUnit(t, 1, unit).Add(-time.Millisecond)
		}

		return t, true
	default:
		return t, false
	}
}
