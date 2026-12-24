package redshift

import (
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

const (
	atLayout       = "2006-01-02T15:04:05"
	cronFieldCount = 6
	daysPerWeek    = 7
	monthsPerYear  = 12
	minCronYear    = 1970
	maxCronYear    = 2199
	maxMinute      = 59
	maxHour        = 23
	maxDayOfMonth  = 31
	maxWeekOfMonth = 5
	// cronAny marks the day field that does not take part ("?").
	cronAny      = "?"
	cronSaturday = "SAT"
)

//nolint:gochecknoglobals // static lookup tables
var (
	cronMonths = map[string]int{
		"JAN": 1, "FEB": 2, "MAR": 3, "APR": 4, "MAY": 5, "JUN": 6,
		"JUL": 7, "AUG": 8, "SEP": 9, "OCT": 10, "NOV": 11, "DEC": 12,
	}
	cronWeekdays = map[string]int{"SUN": 1, "MON": 2, "TUE": 3, "WED": 4, "THU": 5, "FRI": 6, cronSaturday: 7}
)

// schedule works out when a scheduled action runs.
type schedule interface {
	// next returns the first run after the given time, or false when there is none.
	next(after time.Time) (time.Time, bool)
}

type atSchedule time.Time

func (s atSchedule) next(after time.Time) (time.Time, bool) {
	t := time.Time(s)

	return t, t.After(after)
}

// cronSchedule is a parsed AWS cron expression in UTC. dayMatches covers both
// day fields: exactly one of them is in use.
type cronSchedule struct {
	minute     int
	hours      map[int]bool
	months     map[int]bool
	years      map[int]bool
	dayMatches func(day time.Time) bool
}

func errInvalidSchedule(expr, reason string) error {
	return newFault(cerrors.InvalidArgument, "InvalidSchedule", "the schedule %q is not valid: %s", expr, reason)
}

// parseSchedule reads "at(yyyy-mm-ddThh:mm:ss)" or
// "cron(minutes hours day-of-month month day-of-week year)".
func parseSchedule(expr string) (schedule, error) {
	if body, ok := scheduleBody(expr, "at("); ok {
		t, err := time.Parse(atLayout, body)
		if err != nil {
			return nil, errInvalidSchedule(expr, "at() takes yyyy-mm-ddThh:mm:ss")
		}

		return atSchedule(t), nil
	}

	if body, ok := scheduleBody(expr, "cron("); ok {
		s, reason := parseCron(body)
		if reason != "" {
			return nil, errInvalidSchedule(expr, reason)
		}

		return s, nil
	}

	return nil, errInvalidSchedule(expr, "use at(...) or cron(...)")
}

func scheduleBody(expr, prefix string) (string, bool) {
	if !strings.HasPrefix(expr, prefix) || !strings.HasSuffix(expr, ")") {
		return "", false
	}

	return expr[len(prefix) : len(expr)-1], true
}

// parseCron returns the parsed expression, or the reason it is not valid.
func parseCron(body string) (s *cronSchedule, reason string) {
	f := strings.Fields(strings.ToUpper(body))
	if len(f) != cronFieldCount {
		return nil, "cron() takes six fields"
	}

	minutes, okMinute := cronSet(f[0], 0, maxMinute, nil)
	hours, okHour := cronSet(f[1], 0, maxHour, nil)
	months, okMonth := cronSet(f[3], 1, monthsPerYear, cronMonths)
	years, okYear := cronSet(f[5], minCronYear, maxCronYear, nil)

	if !okMinute || !okHour || !okMonth || !okYear {
		return nil, "a field is out of range or malformed"
	}

	// Two minutes in the same hour are always less than an hour apart.
	if len(minutes) != 1 {
		return nil, "invocations must be at least one hour apart"
	}

	days, ok := cronDays(f[2], f[4])
	if !ok {
		return nil, "one of day-of-month and day-of-week must be ?, and the other must be valid"
	}

	s = &cronSchedule{hours: hours, months: months, years: years, dayMatches: days}
	for v := range minutes {
		s.minute = v
	}

	return s, ""
}

// cronSet expands a field of numbers, names, ranges, steps and commas.
func cronSet(field string, lo, hi int, names map[string]int) (map[int]bool, bool) {
	out := map[int]bool{}

	for _, part := range strings.Split(field, ",") {
		from, to, step, ok := cronRange(part, lo, hi, names)
		if !ok {
			return nil, false
		}

		for v := from; v <= to; v += step {
			out[v] = true
		}
	}

	return out, true
}

func cronRange(part string, lo, hi int, names map[string]int) (from, to, step int, ok bool) {
	body, stepText, hasStep := strings.Cut(part, "/")
	step = 1

	if hasStep {
		n, err := strconv.Atoi(stepText)
		if err != nil || n < 1 {
			return 0, 0, 0, false
		}

		step = n
	}

	if body == "*" {
		return lo, hi, step, true
	}

	first, last, isRange := strings.Cut(body, "-")

	from, okFrom := cronValue(first, lo, hi, names)
	to, okTo := from, okFrom

	switch {
	case isRange:
		to, okTo = cronValue(last, lo, hi, names)
	case hasStep:
		to = hi
	}

	return from, to, step, okFrom && okTo && from <= to
}

func cronValue(text string, lo, hi int, names map[string]int) (int, bool) {
	if v, ok := names[text]; ok {
		return v, true
	}

	v, err := strconv.Atoi(text)

	return v, err == nil && v >= lo && v <= hi
}

// cronDays builds the day test from the two day fields. Exactly one is "?".
func cronDays(dayOfMonth, dayOfWeek string) (func(time.Time) bool, bool) {
	switch {
	case (dayOfMonth == cronAny) == (dayOfWeek == cronAny):
		return nil, false
	case dayOfWeek == cronAny:
		return cronMonthDays(dayOfMonth)
	default:
		return cronWeekDays(dayOfWeek)
	}
}

// cronMonthDays handles numbers plus L (last day), LW (last weekday) and nW
// (the weekday nearest to day n, within the month).
func cronMonthDays(field string) (func(time.Time) bool, bool) {
	switch field {
	case "L":
		return func(d time.Time) bool { return d.Day() == lastDay(d) }, true
	case "LW":
		return func(d time.Time) bool { return d.Day() == nearestWeekday(d, lastDay(d)) }, true
	}

	if day, ok := strings.CutSuffix(field, "W"); ok {
		n, valid := cronValue(day, 1, maxDayOfMonth, nil)

		return func(d time.Time) bool { return n <= lastDay(d) && d.Day() == nearestWeekday(d, n) }, valid
	}

	set, ok := cronSet(field, 1, maxDayOfMonth, nil)

	return func(d time.Time) bool { return set[d.Day()] }, ok
}

// cronWeekDays handles numbers and names (1 or SUN to 7 or SAT) plus L
// (Saturday), nL (the last such day of the month) and n#k (the k-th one).
func cronWeekDays(field string) (func(time.Time) bool, bool) {
	if field == "L" {
		field = cronSaturday
	}

	if day, ok := strings.CutSuffix(field, "L"); ok {
		n, valid := cronValue(day, 1, daysPerWeek, cronWeekdays)

		return func(d time.Time) bool { return cronWeekday(d) == n && d.Day()+daysPerWeek > lastDay(d) }, valid
	}

	if day, week, ok := strings.Cut(field, "#"); ok {
		n, validDay := cronValue(day, 1, daysPerWeek, cronWeekdays)
		k, validWeek := cronValue(week, 1, maxWeekOfMonth, nil)

		return func(d time.Time) bool { return cronWeekday(d) == n && (d.Day()-1)/daysPerWeek+1 == k }, validDay && validWeek
	}

	set, ok := cronSet(field, 1, daysPerWeek, cronWeekdays)

	return func(d time.Time) bool { return set[cronWeekday(d)] }, ok
}

// cronWeekday numbers the days from Sunday = 1.
func cronWeekday(d time.Time) int { return int(d.Weekday()) + 1 }

func lastDay(d time.Time) int {
	return time.Date(d.Year(), d.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// nearestWeekday returns the Monday-to-Friday day closest to day n of d's
// month, without leaving the month.
func nearestWeekday(d time.Time, n int) int {
	const twoDays = 2

	weekday := time.Date(d.Year(), d.Month(), n, 0, 0, 0, 0, time.UTC).Weekday()

	if weekday == time.Saturday {
		if n == 1 {
			return n + twoDays
		}

		return n - 1
	}

	if weekday == time.Sunday {
		if n == lastDay(d) {
			return n - twoDays
		}

		return n + 1
	}

	return n
}

func (s *cronSchedule) next(after time.Time) (time.Time, bool) {
	after = after.UTC()
	month := time.Date(max(after.Year(), minCronYear), after.Month(), 1, 0, 0, 0, 0, time.UTC)

	for ; month.Year() <= maxCronYear; month = month.AddDate(0, 1, 0) {
		if !s.years[month.Year()] || !s.months[int(month.Month())] {
			continue
		}

		if t, ok := s.nextInMonth(month, after); ok {
			return t, true
		}
	}

	return time.Time{}, false
}

func (s *cronSchedule) nextInMonth(month, after time.Time) (time.Time, bool) {
	for day := month; day.Month() == month.Month(); day = day.AddDate(0, 0, 1) {
		if !day.AddDate(0, 0, 1).After(after) || !s.dayMatches(day) {
			continue
		}

		for hour := 0; hour <= maxHour; hour++ {
			t := time.Date(day.Year(), day.Month(), day.Day(), hour, s.minute, 0, 0, time.UTC)
			if s.hours[hour] && t.After(after) {
				return t, true
			}
		}
	}

	return time.Time{}, false
}
