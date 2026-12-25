package scheduler

import (
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/cron"
)

// Cloud Scheduler also accepts the English-like App Engine cron ("groc")
// format. Google's examples include "every 5 minutes", "every minute",
// "every 60 minutes on mon,wed", "every 2 hours synchronized",
// "every sun,tue,thu 9:00", "1st friday of quarter 9:00",
// "1,3,4,7,11,18,29 of jan,jul 12:34" and
// "second,4th tue,thursday of 3rd month of quarter 18:30".
// https://cloud.google.com/scheduler/docs/configuring/cron-job-schedules
// https://cloud.google.com/appengine/docs/flexible/scheduling-jobs-with-cron-yaml
const (
	grocEvery     = "every"
	grocOf        = "of"
	grocOn        = "on"
	grocFrom      = "from"
	grocTo        = "to"
	grocSync      = "synchronized"
	grocAllDays   = "day"
	grocAllMonths = "month"
	grocQuarter   = "quarter"

	daysPerWeek      = 7
	monthsPerQuarter = 3
	maxOrdinal       = 31 // Google's syntax lists ordinals up to 31st/thirtyfirst
	minutesPerHour   = 60
	minutesPerDay    = 24 * minutesPerHour
	noonHour         = 12
	// maxIntervalMinutes caps "every N minutes|hours" at a year. It keeps
	// N*unit far from integer overflow on any platform.
	maxIntervalMinutes = 366 * minutesPerDay
	searchDays         = searchYears * 366 // how far ahead a day-based schedule is searched
	ordinalSuffix      = 2                 // "st", "nd", "rd", "th"
	maxClockHourDigits = 2

	minuteMax = 59
	hourMax   = 23
	domMax    = 31
	monthMin  = 1
	monthMax  = 12
	dowMax    = 6
	// searchYears covers a leap day, which can be eight years away.
	searchYears = 9
)

// grocInterval is "every N minutes|hours", optionally limited to a daily
// window ("from HH:MM to HH:MM"), aligned to midnight ("synchronized"), and/or
// limited to weekdays ("on mon,wed").
type grocInterval struct {
	every          int    // minutes
	fromMin, toMin int    // minutes after midnight, inclusive; toMin > minutesPerDay when the window crosses midnight
	wallClock      bool   // true for "synchronized" and "from..to": slots are wall-clock times
	weekdays       uint64 // bitset of time.Weekday the interval runs on
}

// grocCustom is "(every|ORDINALS) (day|WEEKDAYS) [of MONTHSPEC] TIME" or
// "DAYNUMS of MONTHSPEC TIME".
type grocCustom struct {
	weekdays uint64 // bitset of time.Weekday; 0 means "use days"
	ordinals uint64 // bitset 1..31 of the weekday's occurrence in the month; 0 = every
	days     uint64 // bitset 1..31 of days of the month
	months   uint64 // bitset 1..12
	atMin    int    // minutes after midnight
}

// parseGroc parses an English-like schedule, reporting false when it is not
// one Cloud Scheduler would accept.
func parseGroc(expr string) (fireSchedule, bool) {
	toks := strings.Fields(strings.ToLower(expr))
	if len(toks) == 0 {
		return nil, false
	}

	if iv, ok := parseGrocInterval(toks); ok {
		return iv, true
	}

	if c, ok := parseGrocCustom(toks); ok {
		return c, true
	}

	return nil, false
}

// parseGrocInterval parses "every [N] minutes|mins|hours [synchronized |
// from TIME to TIME] [on WEEKDAYS]". N may be left out with a singular unit
// ("every minute", "every hour").
func parseGrocInterval(toks []string) (*grocInterval, bool) {
	if len(toks) < 2 || toks[0] != grocEvery {
		return nil, false
	}

	every, rest, ok := parseGrocEvery(toks[1:])
	if !ok {
		return nil, false
	}

	iv := &grocInterval{every: every, fromMin: 0, toMin: minutesPerDay - 1, weekdays: allBits(0, dowMax)}

	scope, on := splitOn(rest)
	if !iv.setScope(scope) || !iv.setOn(on) {
		return nil, false
	}

	return iv, true
}

// parseGrocEvery parses "[N] UNIT" into minutes and returns the tokens after
// it. Without N the unit must be singular ("every minute", not "every
// minutes"); N*unit is capped at maxIntervalMinutes.
func parseGrocEvery(toks []string) (minutes int, rest []string, ok bool) {
	n, explicit := cron.Digits(toks[0])
	if explicit {
		toks = toks[1:]
	} else {
		n = 1
	}

	if len(toks) == 0 {
		return 0, nil, false
	}

	unit, ok := grocUnitMinutes(toks[0])
	if !ok || n < 1 || n > maxIntervalMinutes/unit || (!explicit && strings.HasSuffix(toks[0], "s")) {
		return 0, nil, false
	}

	return n * unit, toks[1:], true
}

// splitOn splits off a trailing "on WEEKDAYS" clause.
func splitOn(toks []string) (scope, on []string) {
	for i, tok := range toks {
		if tok == grocOn {
			return toks[:i], toks[i:]
		}
	}

	return toks, nil
}

// setOn parses an optional "on WEEKDAYS" clause.
func (g *grocInterval) setOn(on []string) bool {
	const onToks = 2

	if len(on) == 0 {
		return true
	}

	if len(on) != onToks {
		return false
	}

	wd, ok := parseWeekdays(on[1])
	g.weekdays = wd

	return ok
}

// setScope parses the optional interval scope: nothing, "synchronized", or
// "from TIME to TIME".
func (g *grocInterval) setScope(scope []string) bool {
	const windowToks = 4

	switch {
	case len(scope) == 0:
		return true
	case len(scope) == 1:
		// A synchronized interval splits the day evenly, so it must divide 24
		// hours ("every 5 hours synchronized" is an error).
		g.wallClock = true
		return scope[0] == grocSync && minutesPerDay%g.every == 0
	case len(scope) != windowToks || scope[0] != grocFrom || scope[2] != grocTo:
		return false
	}

	from, okFrom := parseClock(scope[1])
	to, okTo := parseClock(scope[3])

	if !okFrom || !okTo {
		return false
	}

	// "from 22:00 to 02:00" runs overnight: the window ends the next day.
	if to < from {
		to += minutesPerDay
	}

	g.fromMin, g.toMin, g.wallClock = from, to, true

	return true
}

// grocUnitMinutes maps an interval unit to its length in minutes.
func grocUnitMinutes(u string) (int, bool) {
	switch u {
	case "minutes", "mins", "minute", "min":
		return 1, true
	case "hours", "hour":
		return minutesPerHour, true
	default:
		return 0, false
	}
}

// parseClock parses "H:MM" or "HH:MM" (0:00..23:59) into minutes after
// midnight. Google's own examples use both ("9:00", "09:00").
func parseClock(s string) (int, bool) {
	hh, mm, ok := strings.Cut(s, ":")
	if !ok || hh == "" || len(hh) > maxClockHourDigits || len(mm) != 2 {
		return 0, false
	}

	h, okH := cron.Digits(hh)
	m, okM := cron.Digits(mm)

	if !okH || !okM || h > hourMax || m > minuteMax {
		return 0, false
	}

	return h*minutesPerHour + m, true
}

// parseGrocCustom parses the day-based forms, each ending in a time:
//
//	(every|ORDINALS) (day|WEEKDAYS) [of MONTHSPEC] TIME
//	DAYNUMS of MONTHSPEC TIME
//
// MONTHSPEC is "month", a list of months, "quarter" (the first month of each
// quarter) or "ORDINALS month of quarter".
func parseGrocCustom(toks []string) (*grocCustom, bool) {
	const minBody = 2

	at, ok := parseClock(toks[len(toks)-1])
	if !ok {
		return nil, false
	}

	body := toks[:len(toks)-1]
	if len(body) < minBody {
		return nil, false
	}

	c := &grocCustom{atMin: at, months: allBits(monthMin, monthMax)}

	switch {
	case body[1] == grocOf:
		ok = c.setDayNumbers(body[0]) && c.setMonthSpec(body[2:])
	case len(body) == minBody:
		ok = c.setDays(body[0], body[1])
	default:
		ok = body[2] == grocOf && c.setDays(body[0], body[1]) && c.setMonthSpec(body[3:])
	}

	if !ok {
		return nil, false
	}

	return c, true
}

// setDays fills the weekday selection from the TYPE ("every" or ordinals) and
// VALUE ("day" or weekday names) tokens.
func (c *grocCustom) setDays(kind, value string) bool {
	if kind != grocEvery {
		ord, ok := parseList(kind, 1, maxOrdinal, ordinalNumber)
		if !ok {
			return false
		}

		c.ordinals = ord
	}

	wd, ok := parseWeekdays(value)
	c.weekdays = wd

	return ok
}

// setDayNumbers parses a comma list of days of the month (1..31).
func (c *grocCustom) setDayNumbers(value string) bool {
	days, ok := parseList(value, 1, domMax, dayNumber)
	c.days = days

	return ok
}

// setMonthSpec parses "month", a month list, "quarter", or
// "ORDINALS month of quarter".
func (c *grocCustom) setMonthSpec(spec []string) bool {
	const quarterMonthToks = 4

	switch {
	case len(spec) == 1 && spec[0] == grocAllMonths:
		return true
	case len(spec) == 1 && spec[0] == grocQuarter:
		c.months = quarterMonths(1 << 1)
		return true
	case len(spec) == 1:
		m, ok := parseList(spec[0], monthMin, monthMax, grocMonth)
		c.months = m

		return ok
	case len(spec) == quarterMonthToks && spec[1] == grocAllMonths && spec[2] == grocOf && spec[3] == grocQuarter:
		ord, ok := parseList(spec[0], 1, monthsPerQuarter, ordinalNumber)
		c.months = quarterMonths(ord)

		return ok
	default:
		return false
	}
}

// quarterMonths expands a bitset of month-of-quarter ordinals (1..3) to the
// matching months of the year: 1st month of quarter is Jan, Apr, Jul, Oct.
func quarterMonths(ordinals uint64) uint64 {
	var months uint64

	for o := 1; o <= monthsPerQuarter; o++ {
		if !cron.Has(ordinals, o) {
			continue
		}

		for q := 0; q < monthMax; q += monthsPerQuarter {
			months |= 1 << uint(q+o)
		}
	}

	return months
}

// parseWeekdays parses "day" or a comma list of weekday names.
func parseWeekdays(value string) (uint64, bool) {
	if value == grocAllDays {
		return allBits(0, dowMax), true
	}

	return parseList(value, 0, dowMax, grocWeekday)
}

// parseList parses a comma list where each item maps to lo..hi via conv.
func parseList(s string, lo, hi int, conv func(string) (int, bool)) (uint64, bool) {
	var bits uint64

	for _, item := range strings.Split(s, ",") {
		v, ok := conv(item)
		if !ok || v < lo || v > hi {
			return 0, false
		}

		bits |= 1 << uint(v)
	}

	return bits, true
}

// allBits returns a bitset with lo..hi set.
func allBits(lo, hi int) uint64 {
	var bits uint64
	for v := lo; v <= hi; v++ {
		bits |= 1 << uint(v)
	}

	return bits
}

// dayNumber parses a plain day-of-month number ("3" or "03").
func dayNumber(s string) (int, bool) {
	return cron.Digits(s)
}

// ordinalNumber parses "1st".."31st" or "first".."thirtyfirst".
func ordinalNumber(s string) (int, bool) {
	if n := wordIndex(s, "first", "second", "third", "fourth", "fifth", "sixth", "seventh", "eighth", "ninth",
		"tenth", "eleventh", "twelfth", "thirteenth", "fourteenth", "fifteenth", "sixteenth", "seventeenth",
		"eighteenth", "nineteenth", "twentieth", "twentyfirst", "twentysecond", "twentythird", "twentyfourth",
		"twentyfifth", "twentysixth", "twentyseventh", "twentyeighth", "twentyninth", "thirtieth",
		"thirtyfirst"); n >= 0 {
		return n + 1, true
	}

	if len(s) <= ordinalSuffix {
		return 0, false
	}

	n, ok := cron.Digits(s[:len(s)-ordinalSuffix])
	if !ok || ordinalSuffixFor(n) != s[len(s)-ordinalSuffix:] {
		return 0, false
	}

	return n, true
}

// ordinalSuffixFor returns the English ordinal suffix for n: 1st, 2nd, 3rd,
// 4th, 11th-13th, 21st, 22nd, 23rd, 31st.
func ordinalSuffixFor(n int) string {
	const ten, teenLo, teenHi, th = 10, 11, 13, "th"

	if n%(ten*ten) >= teenLo && n%(ten*ten) <= teenHi {
		return th
	}

	switch n % ten {
	case 1:
		return "st"
	case 2: //nolint:mnd // ordinal numbers
		return "nd"
	case 3: //nolint:mnd // ordinal numbers
		return "rd"
	default:
		return th
	}
}

// grocWeekday accepts a full or three-letter weekday name.
func grocWeekday(s string) (int, bool) {
	if n := wordIndex(s, "sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"); n >= 0 {
		return n, true
	}

	return cron.Weekday(s)
}

// grocMonth accepts a full or three-letter month name.
func grocMonth(s string) (int, bool) {
	if n := wordIndex(s, "january", "february", "march", "april", "may", "june",
		"july", "august", "september", "october", "november", "december"); n >= 0 {
		return n + monthMin, true
	}

	return cron.Month(s)
}

// wordIndex returns the position of s among words, or -1.
func wordIndex(s string, words ...string) int {
	for i, w := range words {
		if s == w {
			return i
		}
	}

	return -1
}
