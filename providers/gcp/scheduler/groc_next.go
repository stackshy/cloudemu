package scheduler

import (
	"time"

	"github.com/stackshy/cloudemu/v2/internal/cron"
)

// maxIntervalSteps bounds how many candidate runs an interval longer than a
// day tries before giving up (one that never lands on a listed weekday).
const maxIntervalSteps = 2 * 366

// nextFire returns the interval's first run after `after`.
//
// "synchronized" and "from..to" intervals run at wall-clock slots each day,
// counted from the window start. A plain "every N minutes|hours" interval
// shorter than a day is stepped in elapsed time from local midnight, so it
// lands on the hour and stays evenly spaced through a repeated fall-back hour.
// Whole-day intervals step whole calendar days. Other intervals longer than a
// day step from the anchor date at the zone's offset at `after`, so their
// predicted run can move by the DST change when `after` crosses one. Real Cloud
// Scheduler counts a plain interval from the end of the previous run, which the
// emulator does not track because it never fires jobs.
func (g *grocInterval) nextFire(after time.Time, loc *time.Location) (time.Time, bool) {
	switch {
	case g.wallClock:
		return g.nextWallClockSlot(after, loc)
	case g.every%minutesPerDay == 0:
		// Whole days, "every 24 hours" included, stay at local midnight even
		// on 23- and 25-hour daylight-saving days.
		return g.nextWholeDays(after, loc)
	case g.every < minutesPerDay:
		return g.nextFromMidnight(after, loc)
	default:
		return g.nextLong(after, loc)
	}
}

// nextFromMidnight steps an interval of at most a day from each local
// midnight, moving to the next day (and its weekday check) when the day ends.
func (g *grocInterval) nextFromMidnight(after time.Time, loc *time.Location) (time.Time, bool) {
	step := time.Duration(g.every) * time.Minute
	local := after.In(loc)

	for d := 0; d <= daysPerWeek; d++ {
		start := startOfDay(local.Year(), local.Month(), local.Day()+d, loc)
		end := startOfDay(local.Year(), local.Month(), local.Day()+d+1, loc)

		if !cron.Has(g.weekdays, int(start.Weekday())) {
			continue
		}

		t := start
		if !t.After(after) {
			t = start.Add((after.Sub(start)/step + 1) * step)
		}

		if t.Before(end) {
			return t, true
		}
	}

	return time.Time{}, false
}

// nextWholeDays steps an interval of whole days on the calendar from a fixed
// anchor date, so runs stay at local midnight whatever the zone's offset
// history. With an "on" clause the anchor moves to the first listed weekday,
// so "every 168 hours on tue" runs every Tuesday.
func (g *grocInterval) nextWholeDays(after time.Time, loc *time.Location) (time.Time, bool) {
	days := g.every / minutesPerDay
	anchor := anchorDate(g.weekdays)
	local := after.In(loc)

	// First candidate date on the anchor's cycle, on or after after's date.
	date := civilDate(local.Year(), local.Month(), local.Day())
	offset := civilDays(anchor, date) % days
	date = date.AddDate(0, 0, (days-offset)%days)

	for i := 0; i < maxIntervalSteps; i++ {
		t := startOfDay(date.Year(), date.Month(), date.Day(), loc)
		if t.After(after) && cron.Has(g.weekdays, int(date.Weekday())) {
			return t, true
		}

		date = date.AddDate(0, 0, days)
	}

	return time.Time{}, false
}

// nextLong steps an interval longer than a day that is not whole days (e.g.
// "every 25 hours") in elapsed time from midnight of the anchor date. The
// anchor uses the zone's offset at `after` rather than its offset in the
// anchor year, so runs land on the hour even in zones whose offset has
// changed since (Asia/Colombo, Pacific/Norfolk).
func (g *grocInterval) nextLong(after time.Time, loc *time.Location) (time.Time, bool) {
	a := anchorDate(g.weekdays)
	_, offset := after.In(loc).Zone()
	anchor := time.Date(a.Year(), a.Month(), a.Day(), 0, 0, 0, 0, time.FixedZone("", offset))
	step := time.Duration(g.every) * time.Minute

	for i := 0; i < maxIntervalSteps; i++ {
		t := anchor.Add((floorDiv(after.Sub(anchor), step) + 1) * step)
		if cron.Has(g.weekdays, int(t.In(loc).Weekday())) {
			return t, true
		}

		after = t
	}

	return time.Time{}, false
}

// floorDiv divides rounding toward negative infinity, so a time before the
// anchor still steps to the next run rather than skipping one.
func floorDiv(d, step time.Duration) time.Duration {
	q := d / step
	if d%step != 0 && d < 0 {
		q--
	}

	return q
}

// nextWallClockSlot finds the first window slot after `after`. Yesterday's
// window is included in case it runs past midnight. A slot whose wall-clock
// time does not exist (a daylight-saving gap) is skipped, as cron does.
func (g *grocInterval) nextWallClockSlot(after time.Time, loc *time.Location) (time.Time, bool) {
	local := after.In(loc)

	for d := -1; d <= daysPerWeek; d++ {
		day := time.Date(local.Year(), local.Month(), local.Day()+d, noonHour, 0, 0, 0, loc)
		if !cron.Has(g.weekdays, int(day.Weekday())) {
			continue
		}

		for m := g.fromMin; m <= g.toMin; m += g.every {
			if t, ok := wallClock(day, m, loc); ok && t.After(after) {
				return t, true
			}
		}
	}

	return time.Time{}, false
}

// nextFire walks forward day by day to the first matching day whose run time
// is after `after`. Each day is anchored at noon so a daylight-saving change at
// midnight cannot shift it onto the previous date; a run time that falls in a
// daylight-saving gap is skipped, as cron does.
func (c *grocCustom) nextFire(after time.Time, loc *time.Location) (time.Time, bool) {
	local := after.In(loc)

	for i := 0; i < searchDays; i++ {
		day := time.Date(local.Year(), local.Month(), local.Day()+i, noonHour, 0, 0, 0, loc)
		if !c.matches(day) {
			continue
		}

		if t, ok := wallClock(day, c.atMin, loc); ok && t.After(after) {
			return t, true
		}
	}

	return time.Time{}, false
}

// matches reports whether day d is selected by the schedule.
func (c *grocCustom) matches(d time.Time) bool {
	if !cron.Has(c.months, int(d.Month())) {
		return false
	}

	if c.days != 0 {
		return cron.Has(c.days, d.Day())
	}

	if !cron.Has(c.weekdays, int(d.Weekday())) {
		return false
	}

	occurrence := (d.Day()-1)/daysPerWeek + 1

	return c.ordinals == 0 || cron.Has(c.ordinals, occurrence)
}

// wallClock returns the time `minutes` after the start of day's date, as a
// wall-clock time in loc (minutes may exceed a day for an overnight window).
// ok is false when that wall-clock time does not exist because of a
// daylight-saving gap; time.Date would otherwise silently move it.
func wallClock(day time.Time, minutes int, loc *time.Location) (time.Time, bool) {
	dayOffset, clock := minutes/minutesPerDay, minutes%minutesPerDay
	h, m := clock/minutesPerHour, clock%minutesPerHour

	t := time.Date(day.Year(), day.Month(), day.Day()+dayOffset, h, m, 0, 0, loc)
	if t.Hour() != h || t.Minute() != m {
		return t, false
	}

	// In a repeated fall-back hour time.Date may pick either occurrence; use
	// the first, as a job set for that wall-clock time first reaches it then.
	if e := earlierRepeat(t, loc); !e.IsZero() {
		t = e
	}

	return t, true
}

// earlierRepeat returns the earlier instant with the same local wall-clock
// time as t when t falls in a repeated period after clocks go back (by an
// hour, half an hour, or two hours as in Antarctica/Troll), or the zero time.
// The look-back is the size of the offset change at the start of t's zone
// period.
func earlierRepeat(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc)

	periodStart, _ := l.ZoneBounds()
	if periodStart.IsZero() {
		return time.Time{}
	}

	_, offNow := l.Zone()
	_, offBefore := periodStart.Add(-time.Second).In(loc).Zone()

	back := time.Duration(offBefore-offNow) * time.Second
	if back <= 0 {
		return time.Time{}
	}

	e := t.Add(-back)
	el := e.In(loc)

	if e.Before(periodStart) && el.YearDay() == l.YearDay() && el.Hour() == l.Hour() && el.Minute() == l.Minute() {
		return e
	}

	return time.Time{}
}

// Anchor date for intervals longer than a day: Sunday 2 January 2000. Whole-day
// intervals count calendar days from it; other long intervals use it at the
// zone's current offset (see nextLong), since some zones' offsets have
// changed since then.
const (
	anchorYear  = 2000
	anchorMonth = time.January
	anchorDay   = 2
)

// anchorDate returns the anchor date, moved forward to the first weekday in
// weekdays (the anchor itself is a Sunday).
func anchorDate(weekdays uint64) time.Time {
	d := civilDate(anchorYear, anchorMonth, anchorDay)
	for i := 0; i < daysPerWeek && !cron.Has(weekdays, int(d.Weekday())); i++ {
		d = d.AddDate(0, 0, 1)
	}

	return d
}

// civilDate is a calendar date with no zone, for counting days.
func civilDate(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// civilDays returns the whole days from a to b (both civil dates).
func civilDays(a, b time.Time) int {
	const hoursPerDay = 24

	return int(b.Sub(a).Hours()) / hoursPerDay
}

// startOfDay returns the first instant of the date in loc. When midnight
// happens twice it returns the first one. When midnight falls in a
// daylight-saving gap (time.Date then normalizes onto the previous day) or the
// date does not exist at all (Pacific/Apia skipped 30 December 2011), it
// returns the first instant after it, in half-hour steps.
func startOfDay(y int, m time.Month, d int, loc *time.Location) time.Time {
	const gapStep, maxGapSteps = 30 * time.Minute, 4 * 24 * 2

	want := civilDate(y, m, d)
	t := time.Date(want.Year(), want.Month(), want.Day(), 0, 0, 0, 0, loc)

	if e := earlierRepeat(t, loc); !e.IsZero() {
		return e
	}

	for i := 0; i < maxGapSteps && localDate(t, loc).Before(want); i++ {
		t = t.Add(gapStep)
	}

	return t
}

// localDate returns t's calendar date in loc, as a civil date.
func localDate(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc)
	return civilDate(l.Year(), l.Month(), l.Day())
}
