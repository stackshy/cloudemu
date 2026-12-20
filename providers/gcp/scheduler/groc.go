package scheduler

import (
	"strings"
	"time"
)

// Cloud Scheduler also accepts the English-like App Engine cron ("groc")
// format, e.g. "every 5 minutes", "every 2 hours synchronized",
// "every monday 09:00" or "1st,3rd tuesday of sep,oct 17:00".
// https://cloud.google.com/appengine/docs/flexible/scheduling-jobs-with-cron-yaml
const (
	grocEvery     = "every"
	grocOf        = "of"
	grocFrom      = "from"
	grocTo        = "to"
	grocSync      = "synchronized"
	grocAllDays   = "day"
	grocAllMonths = "month"

	daysPerWeek    = 7
	maxOrdinal     = 31 // Google's syntax lists ordinals up to 31st/thirtyfirst
	minutesPerHour = 60
	minutesPerDay  = 24 * minutesPerHour
	noonHour       = 12
	// maxIntervalMinutes caps "every N minutes|hours" at a year. It keeps
	// N*unit far from integer overflow on any platform.
	maxIntervalMinutes = 366 * minutesPerDay
	searchDays         = searchYears * 366 // how far ahead a custom schedule is searched
	ordinalSuffix      = 2                 // "st", "nd", "rd", "th"
)

// grocInterval is "every N minutes|hours", optionally limited to a daily
// window ("from HH:MM to HH:MM") or aligned to midnight ("synchronized").
type grocInterval struct {
	every          int // minutes
	fromMin, toMin int // minutes after midnight, inclusive; toMin > minutesPerDay when the window crosses midnight
}

// grocCustom is "(every|ORDINALS) (day|WEEKDAYS|DAYNUMS) [of MONTHS] HH:MM".
type grocCustom struct {
	weekdays uint64 // bitset of time.Weekday; 0 means "use days"
	ordinals uint64 // bitset 1..31 of the weekday's occurrence in the month; 0 = every
	days     uint64 // bitset 1..31 of days of the month
	months   uint64 // bitset 1..12
	atMin    int    // minutes after midnight
}

// parseGroc parses an English-like schedule, reporting false when it is not
// one Cloud Scheduler would accept.
func parseGroc(expr string) (interface {
	nextFire(after time.Time, loc *time.Location) (time.Time, bool)
}, bool,
) {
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

// parseGrocInterval parses "every N minutes|mins|hours [synchronized |
// from HH:MM to HH:MM]".
func parseGrocInterval(toks []string) (*grocInterval, bool) {
	const headToks = 3

	if len(toks) < headToks || toks[0] != grocEvery {
		return nil, false
	}

	n, ok := atoiDigits(toks[1])
	if !ok || n < 1 {
		return nil, false
	}

	unit, ok := grocUnitMinutes(toks[2])
	if !ok || n > maxIntervalMinutes/unit {
		return nil, false
	}

	iv := &grocInterval{every: n * unit, fromMin: 0, toMin: minutesPerDay - 1}
	if !iv.setScope(toks[headToks:]) {
		return nil, false
	}

	return iv, true
}

// setScope parses the optional interval scope: nothing, "synchronized", or
// "from HH:MM to HH:MM".
func (g *grocInterval) setScope(scope []string) bool {
	const windowToks = 4

	switch {
	case len(scope) == 0:
		return true
	case len(scope) == 1:
		// A synchronized interval splits the day evenly, so it must divide 24
		// hours ("every 5 hours synchronized" is an error).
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

	g.fromMin, g.toMin = from, to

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

// parseClock parses "HH:MM" (00:00..23:59) into minutes after midnight.
func parseClock(s string) (int, bool) {
	hh, mm, ok := strings.Cut(s, ":")
	if !ok || len(hh) != 2 || len(mm) != 2 {
		return 0, false
	}

	h, okH := atoiDigits(hh)
	m, okM := atoiDigits(mm)

	if !okH || !okM || h > hourMax || m > minuteMax {
		return 0, false
	}

	return h*minutesPerHour + m, true
}

// nextFire returns the first slot after `after`: slots start at the window's
// start each day and repeat every interval until the window ends. Slots are
// wall-clock times in loc, so "from 09:00" stays at 09:00 across a
// daylight-saving change. A plain "every N minutes" job is treated as a
// whole-day window aligned to midnight; real Cloud Scheduler counts it from the
// end of the previous run, which the emulator does not track because it never
// fires jobs. Yesterday's window is included in case it runs past midnight.
func (g *grocInterval) nextFire(after time.Time, loc *time.Location) (time.Time, bool) {
	local := after.In(loc)

	for d := -1; d <= 1; d++ {
		for m := g.fromMin; m <= g.toMin; m += g.every {
			t := time.Date(local.Year(), local.Month(), local.Day()+d, 0, m, 0, 0, loc)
			if t.After(after) {
				return t, true
			}
		}
	}

	return time.Time{}, false
}

// parseGrocCustom parses the custom-interval forms, each ending in HH:MM:
//
//	(every|ORDINALS) (day|WEEKDAYS) [of (month|MONTHS)] HH:MM
//	DAYNUMS of (month|MONTHS) HH:MM
func parseGrocCustom(toks []string) (*grocCustom, bool) {
	const dayToks, dayNumToks, dayOfToks = 2, 3, 4

	at, ok := parseClock(toks[len(toks)-1])
	if !ok {
		return nil, false
	}

	c := &grocCustom{atMin: at, months: allBits(monthMin, monthMax)}
	body := toks[:len(toks)-1]

	switch {
	case len(body) == dayToks:
		ok = c.setDays(body[0], body[1])
	case len(body) == dayNumToks && body[1] == grocOf:
		ok = c.setDayNumbers(body[0]) && c.setMonths(body[2])
	case len(body) == dayOfToks && body[2] == grocOf:
		ok = c.setDays(body[0], body[1]) && c.setMonths(body[3])
	default:
		ok = false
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

	return c.setWeekdays(value)
}

// setDayNumbers parses a comma list of days of the month (1..31).
func (c *grocCustom) setDayNumbers(value string) bool {
	days, ok := parseList(value, 1, domMax, dayNumber)
	c.days = days

	return ok
}

// setWeekdays parses "day" or a comma list of weekday names.
func (c *grocCustom) setWeekdays(value string) bool {
	if value == grocAllDays {
		c.weekdays = allBits(0, dowMax)
		return true
	}

	wd, ok := parseList(value, 0, dowMax, grocWeekday)
	c.weekdays = wd

	return ok
}

// setMonths parses "month" or a comma list of month names.
func (c *grocCustom) setMonths(value string) bool {
	if value == grocAllMonths {
		return true
	}

	m, ok := parseList(value, monthMin, monthMax, grocMonth)
	c.months = m

	return ok
}

// nextFire walks forward day by day to the first matching day whose HH:MM is
// after `after`.
//
// Each day is anchored at noon so a daylight-saving change at midnight cannot
// shift it onto the previous date, and the run time is built as a wall-clock
// time in loc so "09:00" stays at 09:00 across a daylight-saving change.
func (c *grocCustom) nextFire(after time.Time, loc *time.Location) (time.Time, bool) {
	local := after.In(loc)

	for i := 0; i < searchDays; i++ {
		d := time.Date(local.Year(), local.Month(), local.Day()+i, noonHour, 0, 0, 0, loc)
		if !c.matches(d) {
			continue
		}

		t := time.Date(d.Year(), d.Month(), d.Day(), 0, c.atMin, 0, 0, loc)
		if t.After(after) {
			return t, true
		}
	}

	return time.Time{}, false
}

// matches reports whether day d is selected by the schedule.
func (c *grocCustom) matches(d time.Time) bool {
	if !has(c.months, int(d.Month())) {
		return false
	}

	if c.days != 0 {
		return has(c.days, d.Day())
	}

	if !has(c.weekdays, int(d.Weekday())) {
		return false
	}

	occurrence := (d.Day()-1)/daysPerWeek + 1

	return c.ordinals == 0 || has(c.ordinals, occurrence)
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

// dayNumber parses a plain day-of-month number.
func dayNumber(s string) (int, bool) {
	return atoiDigits(s)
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

	n, ok := atoiDigits(s[:len(s)-ordinalSuffix])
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

	return weekdayNumber(s)
}

// grocMonth accepts a full or three-letter month name.
func grocMonth(s string) (int, bool) {
	if n := wordIndex(s, "january", "february", "march", "april", "may", "june",
		"july", "august", "september", "october", "november", "december"); n >= 0 {
		return n + monthMin, true
	}

	return monthNumber(s)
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
