package scheduler

import (
	"strconv"
	"strings"
	"time"
)

// Unix-cron field bounds, in the order Cloud Scheduler reads them: minute,
// hour, day of month, month, day of week.
// https://cloud.google.com/scheduler/docs/configuring/cron-job-schedules
const (
	cronFieldCount = 5

	minuteMax  = 59
	hourMax    = 23
	domMin     = 1
	domMax     = 31
	monthMin   = 1
	monthMax   = 12
	dowMax     = 6
	dowSunday7 = 7 // 7 is accepted as an alias for Sunday (0)
	nameLen    = 3 // month and weekday names are three-letter abbreviations
	// searchYears is how far ahead nextFire looks before giving up. Leap days
	// can be eight years apart (2096 to 2104), so a 29 February schedule needs
	// at least that.
	searchYears = 9
)

// cronField is the accepted range of one unix-cron field, and whether it takes
// month or weekday names.
type cronField struct {
	lo, hi int
	names  func(string) (int, bool)
}

// cronSpec is a parsed unix-cron schedule. Each field is a bitset of the values
// it matches. domStar and dowStar record whether the day-of-month and
// day-of-week fields were left unrestricted, which decides how they combine.
type cronSpec struct {
	minute, hour, dom, month, dow uint64
	domStar, dowStar              bool
}

// parseCron parses a five-field unix-cron schedule. It reports false for
// anything Cloud Scheduler rejects: a wrong field count, a value out of range,
// an inverted range, a zero or oversized step, or an unknown name.
func parseCron(expr string) (*cronSpec, bool) {
	fields := strings.Fields(expr)
	if len(fields) != cronFieldCount {
		return nil, false
	}

	specs := [cronFieldCount]cronField{
		{lo: 0, hi: minuteMax},
		{lo: 0, hi: hourMax},
		{lo: domMin, hi: domMax},
		{lo: monthMin, hi: monthMax, names: monthNumber},
		{lo: 0, hi: dowSunday7, names: weekdayNumber},
	}

	var bits [cronFieldCount]uint64

	for i, f := range fields {
		b, ok := parseCronField(f, specs[i])
		if !ok {
			return nil, false
		}

		bits[i] = b
	}

	const dowIdx = 4

	// Sunday may be written 7; fold it onto 0.
	if bits[dowIdx]&(1<<dowSunday7) != 0 {
		bits[dowIdx] = bits[dowIdx]&^(1<<dowSunday7) | 1
	}

	return &cronSpec{
		minute: bits[0], hour: bits[1], dom: bits[2], month: bits[3], dow: bits[dowIdx],
		domStar: strings.HasPrefix(fields[2], "*"),
		dowStar: strings.HasPrefix(fields[dowIdx], "*"),
	}, true
}

// parseCronField parses one comma-separated field into a bitset.
func parseCronField(field string, spec cronField) (uint64, bool) {
	var bits uint64

	for _, part := range strings.Split(field, ",") {
		b, ok := parseCronPart(part, spec)
		if !ok {
			return 0, false
		}

		bits |= b
	}

	return bits, true
}

// parseCronPart parses one list item: "*", "N", "A-B", optionally with "/STEP".
func parseCronPart(part string, spec cronField) (uint64, bool) {
	base, stepStr, hasStep := strings.Cut(part, "/")

	step := 1

	if hasStep {
		n, ok := atoiDigits(stepStr)
		if !ok || n < 1 || n > spec.hi {
			return 0, false
		}

		step = n
	}

	lo, hi, ok := parseCronRange(base, spec)
	if !ok {
		return 0, false
	}

	// "N/STEP" runs from N to the end of the field.
	if hasStep && base != "*" && !strings.Contains(base, "-") {
		hi = spec.hi
	}

	var bits uint64
	for v := lo; v <= hi; v += step {
		bits |= 1 << uint(v)
	}

	return bits, true
}

// parseCronRange parses "*", "N" or "A-B" into an inclusive range.
func parseCronRange(base string, spec cronField) (lo, hi int, ok bool) {
	if base == "*" {
		return spec.lo, spec.hi, true
	}

	from, to, isRange := strings.Cut(base, "-")

	lo, ok = cronValue(from, spec)
	if !ok {
		return 0, 0, false
	}

	if !isRange {
		return lo, lo, true
	}

	hi, ok = cronValue(to, spec)
	if !ok || hi < lo {
		return 0, 0, false
	}

	return lo, hi, true
}

// cronValue parses a single number or name within the field's range.
func cronValue(s string, spec cronField) (int, bool) {
	if spec.names != nil {
		if v, ok := spec.names(s); ok {
			return v, true
		}
	}

	v, ok := atoiDigits(s)
	if !ok || v < spec.lo || v > spec.hi {
		return 0, false
	}

	return v, true
}

// maxDigits bounds a schedule number's length so parsing can never overflow;
// no field or interval Cloud Scheduler accepts needs more.
const maxDigits = 9

// atoiDigits parses a plain run of ASCII digits. Unlike strconv.Atoi it
// rejects a sign ("+5", "-5") and overlong numbers.
func atoiDigits(s string) (int, bool) {
	if s == "" || len(s) > maxDigits {
		return 0, false
	}

	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
	}

	n, err := strconv.Atoi(s)

	return n, err == nil
}

// monthNumber maps a three-letter month name (JAN..DEC) to 1..12.
func monthNumber(s string) (int, bool) {
	return nameIndex(s, "JANFEBMARAPRMAYJUNJULAUGSEPOCTNOVDEC", monthMin)
}

// weekdayNumber maps a three-letter weekday name (SUN..SAT) to 0..6.
func weekdayNumber(s string) (int, bool) {
	return nameIndex(s, "SUNMONTUEWEDTHUFRISAT", 0)
}

// nameIndex finds a three-letter name in a packed list and returns its
// position plus base. Matching is case-insensitive.
func nameIndex(s, packed string, base int) (int, bool) {
	if len(s) != nameLen {
		return 0, false
	}

	i := strings.Index(packed, strings.ToUpper(s))
	if i < 0 || i%nameLen != 0 {
		return 0, false
	}

	return i/nameLen + base, true
}

// nextFire returns the first minute strictly after `after` that the schedule
// matches, evaluated in loc's wall clock. It reports false when nothing matches
// within searchYears (e.g. "0 0 30 2 *", which names February 30).
func (c *cronSpec) nextFire(after time.Time, loc *time.Location) (time.Time, bool) {
	t := after.In(loc).Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(searchYears, 0, 0)

	for t.Before(limit) {
		switch {
		case !has(c.month, int(t.Month())):
			t = forward(t, time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, loc))
		case !c.dayMatches(t):
			t = forward(t, time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc))
		case !has(c.hour, t.Hour()):
			// Step by elapsed time, not wall clock: a wall-clock hour that falls
			// in a daylight-saving gap normalizes backwards in time.Date.
			t = t.Add(time.Duration(minutesPerHour-t.Minute()) * time.Minute)
		case !has(c.minute, t.Minute()):
			t = t.Add(time.Minute)
		default:
			return t, true
		}
	}

	return time.Time{}, false
}

// forward returns next when it is later than t. A wall-clock midnight that
// falls in a daylight-saving gap can normalize to an earlier instant, so in
// that case it steps one hour instead, which always makes progress.
func forward(t, next time.Time) time.Time {
	if next.After(t) {
		return next
	}

	return t.Add(time.Hour)
}

// dayMatches applies the unix-cron day rule: when both day fields are
// restricted, a day matches if EITHER matches; otherwise the restricted one
// decides.
func (c *cronSpec) dayMatches(t time.Time) bool {
	domOK := has(c.dom, t.Day())
	dowOK := has(c.dow, int(t.Weekday()))

	if !c.domStar && !c.dowStar {
		return domOK || dowOK
	}

	return domOK && dowOK
}

// has reports whether bit v is set.
func has(bits uint64, v int) bool {
	return bits&(1<<uint(v)) != 0
}
