package scheduler

import "time"

// maxIntervalSteps bounds how many candidate runs an "on WEEKDAYS" interval
// tries before giving up (an interval that never lands on a listed weekday).
const maxIntervalSteps = 2 * 366

// nextFire returns the interval's first run after `after`.
//
// "synchronized" and "from..to" intervals run at wall-clock slots each day,
// counted from the window start. A plain "every N minutes|hours" interval is
// stepped in elapsed time from a fixed anchor (midnight, 1 January 1970, in
// loc), so it stays evenly spaced through daylight-saving changes and over
// intervals longer than a day. Real Cloud Scheduler counts a plain interval
// from the end of the previous run, which the emulator does not track because
// it never fires jobs.
func (g *grocInterval) nextFire(after time.Time, loc *time.Location) (time.Time, bool) {
	if g.wallClock {
		return g.nextWallClockSlot(after, loc)
	}

	return g.nextElapsed(after, loc)
}

// nextElapsed steps a plain interval in elapsed time, skipping runs that fall
// on a weekday the "on" clause leaves out.
func (g *grocInterval) nextElapsed(after time.Time, loc *time.Location) (time.Time, bool) {
	anchor := time.Date(1970, time.January, 1, 0, 0, 0, 0, loc)
	step := time.Duration(g.every) * time.Minute

	for i := 0; i < maxIntervalSteps; i++ {
		k := after.Sub(anchor)/step + 1
		t := anchor.Add(k * step)

		if has(g.weekdays, int(t.In(loc).Weekday())) {
			return t, true
		}

		after = t
		if step < 24*time.Hour {
			// Jump to the end of this local day instead of stepping through it.
			after = startOfNextDay(t, loc).Add(-time.Nanosecond)
		}
	}

	return time.Time{}, false
}

// nextWallClockSlot finds the first window slot after `after`. Yesterday's
// window is included in case it runs past midnight. A slot whose wall-clock
// time does not exist (a daylight-saving gap) is skipped, as cron does.
func (g *grocInterval) nextWallClockSlot(after time.Time, loc *time.Location) (time.Time, bool) {
	local := after.In(loc)

	for d := -1; d <= daysPerWeek; d++ {
		day := time.Date(local.Year(), local.Month(), local.Day()+d, noonHour, 0, 0, 0, loc)
		if !has(g.weekdays, int(day.Weekday())) {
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

// wallClock returns the time `minutes` after the start of day's date, as a
// wall-clock time in loc (minutes may exceed a day for an overnight window).
// ok is false when that wall-clock time does not exist because of a
// daylight-saving gap; time.Date would otherwise silently move it.
func wallClock(day time.Time, minutes int, loc *time.Location) (time.Time, bool) {
	dayOffset, clock := minutes/minutesPerDay, minutes%minutesPerDay
	h, m := clock/minutesPerHour, clock%minutesPerHour

	t := time.Date(day.Year(), day.Month(), day.Day()+dayOffset, h, m, 0, 0, loc)

	return t, t.Hour() == h && t.Minute() == m
}

// startOfNextDay returns local midnight after t's date. A midnight that falls
// in a daylight-saving gap normalizes into the day itself, which is still
// after t.
func startOfNextDay(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc)
	next := time.Date(l.Year(), l.Month(), l.Day()+1, 0, 0, 0, 0, loc)

	if !next.After(t) {
		return t.Add(time.Hour)
	}

	return next
}
