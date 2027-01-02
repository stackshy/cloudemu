package armtemplate

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	isoDateTimeFormat   = "2006-01-02T15:04:05Z"
	compactUTCFormat    = "20060102T150405Z"
	dateTimeSpaceUTC    = "2006-01-02 15:04:05Z"
	dateTimeISO         = "2006-01-02T15:04:05"
	dotNetRoundTrip     = "2006-01-02T15:04:05.0000000Z07:00"
	dotNetRFC1123       = "Mon, 02 Jan 2006 15:04:05 GMT"
	dotNetFullDateTime  = "Monday, January 2, 2006 3:04:05 PM"
	dotNetShortDate     = "01/02/2006"
	dotNetLongDate      = "Monday, 02 January 2006"
	dotNetShortFull     = "Monday, 02 January 2006 15:04"
	dotNetLongFull      = "Monday, 02 January 2006 15:04:05"
	dotNetGeneralShort  = "01/02/2006 15:04"
	dotNetGeneralLong   = "01/02/2006 15:04:05"
	dotNetMonthDay      = "January 02"
	dotNetYearMonth     = "2006 January"
	armDaysPerYear      = 365
	armDaysPerMonth     = 30
	daysPerWeek         = 7
	hoursPerDay         = 24
	minsPerDay          = 1440
	secsPerDay          = 86400
	nanosDigits         = 9
	maxSafeDurationDays = 3650000
	oneDayDuration      = 24 * time.Hour
	minsPerHour         = 60
	secsPerMin          = 60
	twoDigitMod         = 100
	twelveHour          = 12
	dateTimeSepIdx      = 10
	timeStartIdx        = 11
	offsetSuffixLen     = 6
	offsetColonFromEnd  = 3
	fullTokenLen        = 4
	tzSuffixOffset      = "offset"
)

func addDateTime(t map[string]fn) {
	t["datetimeadd"] = eager("dateTimeAdd", pair, triple, fnDateTimeAdd)
	t["datetimetoepoch"] = eager("dateTimeToEpoch", 1, 1, fnDateTimeToEpoch)
	t["datetimefromepoch"] = eager("dateTimeFromEpoch", 1, 1, fnDateTimeFromEpoch)
}

func fnDateTimeAdd(_ *Context, a []any) (any, error) {
	base, tsFmt, err := parseTimestamp(toStr(a[0]))
	if err != nil {
		return nil, fnError("dateTimeAdd", "the base value is not a valid ISO 8601 timestamp")
	}

	dur, err := parseISO8601Duration(toStr(a[1]))
	if err != nil {
		return nil, fnError("dateTimeAdd", err.Error())
	}

	result := base.AddDate(0, 0, int(dur.days)).Add(dur.clock)

	if len(a) == triple {
		return formatDotNetTime(result, toStr(a[pair])), nil
	}

	return tsFmt.format(result), nil
}

func fnDateTimeToEpoch(_ *Context, a []any) (any, error) {
	ts, _, err := parseTimestamp(toStr(a[0]))
	if err != nil {
		return nil, fnError("dateTimeToEpoch", "the value is not a valid ISO 8601 timestamp")
	}

	return ts.UTC().Unix(), nil
}

func fnDateTimeFromEpoch(_ *Context, a []any) (any, error) {
	sec, err := toInt("dateTimeFromEpoch", a[0])
	if err != nil {
		return nil, err
	}

	return time.Unix(sec, 0).UTC().Format(isoDateTimeFormat), nil
}

type timestampFmt struct {
	layout     string
	sep        byte
	fracDigits int
	tzSuffix   string
	custom     bool
}

func (f timestampFmt) format(t time.Time) string {
	if !f.custom {
		return t.Format(f.layout)
	}

	var b strings.Builder

	b.WriteString(t.Format(time.DateOnly))
	b.WriteByte(f.sep)
	b.WriteString(t.Format(time.TimeOnly))

	if f.fracDigits > 0 {
		b.WriteByte('.')
		b.WriteString(formatFraction(t.Nanosecond(), f.fracDigits, false))
	}

	switch f.tzSuffix {
	case "Z", "z":
		b.WriteString(f.tzSuffix)
	case tzSuffixOffset:
		b.WriteString(formatOffset(t, true, true))
	}

	return b.String()
}

func parseTimestamp(raw string) (time.Time, timestampFmt, error) {
	s := strings.TrimSpace(raw)

	for _, layout := range []string{
		compactUTCFormat,
		time.DateOnly,
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, timestampFmt{layout: layout}, nil
		}
	}

	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05Z07:00",
		dateTimeSpaceUTC,
		dateTimeISO,
		time.DateTime,
	} {
		if t, err := time.Parse(layout, s); err == nil {
			_, offset := t.Zone()
			return t.In(time.FixedZone("", offset)), detectTimestampFmt(s), nil
		}
	}

	return time.Time{}, timestampFmt{}, invalid("invalid timestamp")
}

func detectTimestampFmt(s string) timestampFmt {
	f := timestampFmt{custom: true, sep: 'T'}
	if len(s) > dateTimeSepIdx && s[dateTimeSepIdx] == ' ' {
		f.sep = ' '
	}

	rest := ""
	if len(s) > timeStartIdx {
		rest = s[timeStartIdx:]
	}

	f.fracDigits = countFracDigits(rest)
	f.tzSuffix = detectTZSuffix(s, rest)

	return f
}

func countFracDigits(rest string) int {
	dot := strings.IndexByte(rest, '.')
	if dot < 0 {
		return 0
	}

	i := dot + 1
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		i++
	}

	return i - dot - 1
}

func detectTZSuffix(s, rest string) string {
	switch {
	case strings.HasSuffix(s, "Z"):
		return "Z"
	case strings.HasSuffix(s, "z"):
		return "z"
	case len(rest) >= offsetSuffixLen &&
		(rest[len(rest)-offsetSuffixLen] == '+' || rest[len(rest)-offsetSuffixLen] == '-') &&
		rest[len(rest)-offsetColonFromEnd] == ':':
		return tzSuffixOffset
	default:
		return ""
	}
}

type isoDuration struct {
	days  int64
	clock time.Duration
}

func parseISO8601Duration(raw string) (isoDuration, error) {
	sign := int64(1)
	s := strings.TrimSpace(raw)

	if strings.HasPrefix(s, "-") {
		sign = -1
		s = s[1:]
	} else {
		s = strings.TrimPrefix(s, "+")
	}

	if !strings.HasPrefix(s, "P") || len(s) == 1 {
		return isoDuration{}, invalid("the duration is not valid ISO 8601")
	}

	datePart, timePart, hasTime := strings.Cut(s[1:], "T")
	if hasTime && timePart == "" {
		return isoDuration{}, invalid("the duration has an empty time section")
	}

	days, err := parseDurationDate(datePart)
	if err != nil {
		return isoDuration{}, err
	}

	extraDays, clock, err := parseDurationTime(timePart)
	if err != nil {
		return isoDuration{}, err
	}

	days, err = addCheckedDays(days, extraDays)
	if err != nil {
		return isoDuration{}, err
	}

	return isoDuration{days: days * sign, clock: time.Duration(sign) * clock}, nil
}

func addCheckedDays(cur, delta int64) (int64, error) {
	if delta > maxSafeDurationDays-cur || delta < -maxSafeDurationDays-cur {
		return 0, invalid("the duration exceeds supported bounds")
	}

	return cur + delta, nil
}

func parseDurationDate(s string) (int64, error) {
	var total int64

	for s != "" {
		val, unit, rest, err := readDurationPart(s)
		if err != nil {
			return 0, err
		}

		n, err := strconv.ParseInt(val, 10, 64)
		if err != nil || n < 0 {
			return 0, invalid("the duration is not valid ISO 8601")
		}

		delta, err := dateUnitDays(n, unit)
		if err != nil {
			return 0, err
		}

		total, err = addCheckedDays(total, delta)
		if err != nil {
			return 0, err
		}

		s = rest
	}

	return total, nil
}

func dateUnitDays(n int64, unit byte) (int64, error) {
	var mult int64

	switch unit {
	case 'Y':
		mult = armDaysPerYear
	case 'M':
		mult = armDaysPerMonth
	case 'W':
		mult = daysPerWeek
	case 'D':
		mult = 1
	default:
		return 0, invalid("the duration has an unsupported date unit")
	}

	if n > maxSafeDurationDays/mult {
		return 0, invalid("the duration exceeds supported bounds")
	}

	return n * mult, nil
}

func parseDurationTime(s string) (days int64, clock time.Duration, err error) {
	for s != "" {
		val, unit, rest, rerr := readDurationPart(s)
		if rerr != nil {
			return 0, 0, rerr
		}

		addDays, addDur, uerr := timeUnitParts(val, unit)
		if uerr != nil {
			return 0, 0, uerr
		}

		days, err = addCheckedDays(days, addDays)
		if err != nil {
			return 0, 0, err
		}

		clock += addDur
		if clock >= oneDayDuration {
			carry := int64(clock / oneDayDuration)
			clock %= oneDayDuration

			days, err = addCheckedDays(days, carry)
			if err != nil {
				return 0, 0, err
			}
		}

		s = rest
	}

	return days, clock, nil
}

func timeUnitParts(val string, unit byte) (days int64, clock time.Duration, err error) {
	if unit == 'S' {
		return parseDurationSeconds(val)
	}

	n, err := strconv.ParseInt(val, 10, 64)
	if err != nil || n < 0 {
		return 0, 0, invalid("the duration is not valid ISO 8601")
	}

	switch unit {
	case 'H':
		return n / hoursPerDay, time.Duration(n%hoursPerDay) * time.Hour, nil
	case 'M':
		return n / minsPerDay, time.Duration(n%minsPerDay) * time.Minute, nil
	default:
		return 0, 0, invalid("the duration has an unsupported time unit")
	}
}

func parseDurationSeconds(val string) (days int64, clock time.Duration, err error) {
	intPart, fracPart, hasDot := strings.Cut(val, ".")
	if hasDot && (strings.Contains(fracPart, ".") || fracPart == "") {
		return 0, 0, invalid("the duration seconds are not valid")
	}

	secs, err := strconv.ParseInt(intPart, 10, 64)
	if err != nil || secs < 0 {
		return 0, 0, invalid("the duration seconds are not valid")
	}

	var nanos int64

	if hasDot {
		digits := fracPart
		if len(digits) > nanosDigits {
			digits = digits[:nanosDigits]
		}

		for len(digits) < nanosDigits {
			digits += "0"
		}

		nanos, err = strconv.ParseInt(digits, 10, 64)
		if err != nil {
			return 0, 0, invalid("the duration seconds are not valid")
		}
	}

	return secs / secsPerDay, time.Duration(secs%secsPerDay)*time.Second + time.Duration(nanos), nil
}

func readDurationPart(s string) (val string, unit byte, rest string, err error) {
	i := 0
	for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == '.') {
		i++
	}

	if i == 0 || i >= len(s) {
		return "", 0, "", invalid("the duration is not valid ISO 8601")
	}

	return s[:i], s[i], s[i+1:], nil
}

func formatDotNetTime(t time.Time, spec string) string {
	if len(spec) == 1 {
		if out, ok := formatStandardDotNet(t, spec[0]); ok {
			return out
		}
	}

	return formatCustomDotNet(t, spec)
}

type standardFmt struct {
	layout string
	utc    bool
}

var standardDotNetFormats = map[byte]standardFmt{ //nolint:gochecknoglobals // read-only lookup table
	'o': {layout: dotNetRoundTrip},
	'O': {layout: dotNetRoundTrip},
	'r': {layout: dotNetRFC1123, utc: true},
	'R': {layout: dotNetRFC1123, utc: true},
	's': {layout: dateTimeISO},
	'u': {layout: dateTimeSpaceUTC, utc: true},
	'U': {layout: dotNetFullDateTime, utc: true},
	'd': {layout: dotNetShortDate},
	'D': {layout: dotNetLongDate},
	'f': {layout: dotNetShortFull},
	'F': {layout: dotNetLongFull},
	'g': {layout: dotNetGeneralShort},
	'G': {layout: dotNetGeneralLong},
	'm': {layout: dotNetMonthDay},
	'M': {layout: dotNetMonthDay},
	't': {layout: "15:04"},
	'T': {layout: time.TimeOnly},
	'y': {layout: dotNetYearMonth},
	'Y': {layout: dotNetYearMonth},
}

func formatStandardDotNet(t time.Time, spec byte) (string, bool) {
	f, ok := standardDotNetFormats[spec]
	if !ok {
		return "", false
	}

	if f.utc {
		t = t.UTC()
	}

	return t.Format(f.layout), true
}

func formatCustomDotNet(t time.Time, spec string) string {
	var b strings.Builder

	for i := 0; i < len(spec); {
		ch := spec[i]
		if ch == '\'' || ch == '"' {
			i = readQuotedLiteral(&b, spec, i, ch)
			continue
		}

		if (ch == '\\' || ch == '%') && i+1 < len(spec) {
			writeEscapedDotNet(&b, t, ch, spec[i+1])

			i += pair

			continue
		}

		if isDotNetToken(ch) {
			i = consumeDotNetRun(&b, t, spec, i)
			continue
		}

		b.WriteByte(ch)

		i++
	}

	return b.String()
}

func writeEscapedDotNet(b *strings.Builder, t time.Time, esc, next byte) {
	if esc == '\\' {
		b.WriteByte(next)
		return
	}

	writeDotNetToken(b, t, next, 1)
}

func consumeDotNetRun(b *strings.Builder, t time.Time, spec string, start int) int {
	ch := spec[start]
	end := start + 1

	for end < len(spec) && spec[end] == ch {
		end++
	}

	writeDotNetToken(b, t, ch, end-start)

	return end
}

func readQuotedLiteral(b *strings.Builder, spec string, start int, quote byte) int {
	i := start + 1
	for i < len(spec) && spec[i] != quote {
		b.WriteByte(spec[i])

		i++
	}

	if i < len(spec) {
		return i + 1
	}

	return i
}

func isDotNetToken(ch byte) bool {
	switch ch {
	case 'y', 'M', 'd', 'H', 'h', 'm', 's', 'f', 'F', 't', 'z', 'K':
		return true
	default:
		return false
	}
}

func writeDotNetToken(b *strings.Builder, t time.Time, ch byte, n int) {
	switch ch {
	case 'y', 'M', 'd':
		writeDateToken(b, t, ch, n)
	case 'H', 'h', 'm', 's':
		writeTimeToken(b, t, ch, n)
	case 'f', 'F':
		b.WriteString(formatFraction(t.Nanosecond(), n, ch == 'F'))
	case 't', 'z', 'K':
		writeOffsetToken(b, t, ch, n)
	default:
		for range n {
			b.WriteByte(ch)
		}
	}
}

func writeDateToken(b *strings.Builder, t time.Time, ch byte, n int) {
	switch ch {
	case 'y':
		if n >= fullTokenLen {
			fmt.Fprintf(b, "%04d", t.Year())
		} else if n == pair {
			fmt.Fprintf(b, "%02d", t.Year()%twoDigitMod)
		} else {
			fmt.Fprintf(b, "%d", t.Year()%twoDigitMod)
		}
	case 'M':
		writeMonthToken(b, t, n)
	case 'd':
		writeDayToken(b, t, n)
	}
}

func writeMonthToken(b *strings.Builder, t time.Time, n int) {
	switch {
	case n >= fullTokenLen:
		b.WriteString(t.Month().String())
	case n == triple:
		b.WriteString(t.Month().String()[:triple])
	case n == pair:
		fmt.Fprintf(b, "%02d", int(t.Month()))
	default:
		fmt.Fprintf(b, "%d", int(t.Month()))
	}
}

func writeDayToken(b *strings.Builder, t time.Time, n int) {
	switch {
	case n >= fullTokenLen:
		b.WriteString(t.Weekday().String())
	case n == triple:
		b.WriteString(t.Weekday().String()[:triple])
	case n == pair:
		fmt.Fprintf(b, "%02d", t.Day())
	default:
		fmt.Fprintf(b, "%d", t.Day())
	}
}

func writeTimeToken(b *strings.Builder, t time.Time, ch byte, n int) {
	val := 0

	switch ch {
	case 'H':
		val = t.Hour()
	case 'h':
		val = t.Hour() % twelveHour
		if val == 0 {
			val = twelveHour
		}
	case 'm':
		val = t.Minute()
	case 's':
		val = t.Second()
	}

	if n >= pair {
		fmt.Fprintf(b, "%02d", val)
		return
	}

	fmt.Fprintf(b, "%d", val)
}

func writeOffsetToken(b *strings.Builder, t time.Time, ch byte, n int) {
	switch ch {
	case 't':
		ampm := "AM"
		if t.Hour() >= twelveHour {
			ampm = "PM"
		}

		if n == 1 {
			ampm = ampm[:1]
		}

		b.WriteString(ampm)
	case 'z':
		b.WriteString(formatOffset(t, n >= pair, n >= triple))
	case 'K':
		_, off := t.Zone()
		if off == 0 && t.Location() == time.UTC {
			b.WriteByte('Z')
			return
		}

		b.WriteString(formatOffset(t, true, true))
	}
}

func formatOffset(t time.Time, padHour, includeMin bool) string {
	_, off := t.Zone()
	sign := "+"

	if off < 0 {
		sign = "-"
		off = -off
	}

	totalMin := off / secsPerMin
	h := totalMin / minsPerHour
	m := totalMin % minsPerHour

	if includeMin {
		return fmt.Sprintf("%s%02d:%02d", sign, h, m)
	}

	if padHour {
		return fmt.Sprintf("%s%02d", sign, h)
	}

	return fmt.Sprintf("%s%d", sign, h)
}

func formatFraction(nanos, width int, trim bool) string {
	full := fmt.Sprintf("%09d", nanos)
	if width <= len(full) {
		full = full[:width]
	} else {
		full += strings.Repeat("0", width-len(full))
	}

	if trim {
		return strings.TrimRight(full, "0")
	}

	return full
}
