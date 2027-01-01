package scheduler

import (
	"testing"
	"time"
)

// TestParseScheduleRejects covers the schedules and time zones Cloud Scheduler
// refuses with "Schedule or time zone is invalid.".
func TestParseScheduleRejects(t *testing.T) {
	cases := []struct{ schedule, tz string }{
		{"bogus", ""},
		{"* * * *", ""},      // four fields
		{"* * * * * *", ""},  // six fields
		{"60 * * * *", ""},   // minute out of range
		{"* 24 * * *", ""},   // hour out of range
		{"* * 0 * *", ""},    // day of month starts at 1
		{"* * 32 * *", ""},   // day of month out of range
		{"* * * 13 *", ""},   // month out of range
		{"* * * * 8", ""},    // weekday out of range
		{"5-1 * * * *", ""},  // inverted range
		{"*/0 * * * *", ""},  // zero step
		{"*/60 * * * *", ""}, // step larger than the field
		{"* * L * *", ""},    // L is not supported
		{"* * * FOO *", ""},  // unknown month name
		{"1,,2 * * * *", ""}, // empty list item
		{"every", ""},        // truncated English-like
		{"every 5 fortnights", ""},
		{"every 0 minutes", ""},
		{"every monday 25:00", ""},
		{"every funday 09:00", ""},
		{"32nd monday 09:00", ""}, // ordinals stop at 31st
		{"every 5 minutes from 10:00", ""},
		{"0 9 * * *", "Mars/Olympus_Mons"},
		{"0 9 * * *", "Local"},
	}

	for _, tc := range cases {
		if _, _, err := parseSchedule(tc.schedule, tc.tz); err == nil {
			t.Errorf("parseSchedule(%q, %q) accepted, want rejected", tc.schedule, tc.tz)
		}
	}
}

// TestParseScheduleAccepts covers valid unix-cron and English-like schedules.
func TestParseScheduleAccepts(t *testing.T) {
	cases := []string{
		"* * * * *",
		"*/5 * * * *",
		"0 9 * * 1-5",
		"0 0-12/2 * * *",
		"30 2 1,15 * *",
		"0 0 * JAN-MAR MON",
		"0 0 * * 7",
		"0 0 * * sun",
		"every 5 minutes",
		"every 30 mins",
		"every 2 hours synchronized",
		"every 5 minutes from 10:00 to 14:00",
		"every day 00:00",
		"every monday 09:00",
		"every mon,wed,fri 17:30",
		"1st,third tuesday of sep,oct,nov 17:00",
		"2nd wednesday of month 09:00",
		"1,8,15,22 of month 09:00",
		"1 of jan,april,july,oct 00:00",
	}

	for _, s := range cases {
		if _, _, err := parseSchedule(s, "America/New_York"); err != nil {
			t.Errorf("parseSchedule(%q) = %v, want accepted", s, err)
		}
	}
}

// TestNextFire checks the next run time each schedule form computes.
func TestNextFire(t *testing.T) {
	// Wednesday 2026-12-16 10:07:30 UTC.
	now := time.Date(2026, 12, 16, 10, 7, 30, 0, time.UTC)

	cases := []struct {
		schedule, tz string
		want         time.Time
	}{
		{"* * * * *", "", time.Date(2026, 12, 16, 10, 8, 0, 0, time.UTC)},
		{"*/15 * * * *", "", time.Date(2026, 12, 16, 10, 15, 0, 0, time.UTC)},
		{"0 9 * * *", "", time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)},
		{"0 9 * * MON", "", time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)},
		{"0 0 1 * *", "", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)},
		// Both day fields restricted: the 1st of the month OR any Saturday.
		{"0 0 1 * SAT", "", time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)},
		{"0 0 29 2 *", "", time.Date(2028, 2, 29, 0, 0, 0, 0, time.UTC)},
		// 09:00 in New York (UTC-5 in December) is 14:00 UTC.
		{"0 9 * * *", "America/New_York", time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC)},
		{"every 5 minutes", "", time.Date(2026, 12, 16, 10, 10, 0, 0, time.UTC)},
		{"every 2 hours synchronized", "", time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)},
		{"every 1 hours from 11:30 to 12:30", "", time.Date(2026, 12, 16, 11, 30, 0, 0, time.UTC)},
		{"every 1 hours from 08:00 to 09:00", "", time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)},
		{"every day 09:00", "", time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)},
		{"every wednesday 11:00", "", time.Date(2026, 12, 16, 11, 0, 0, 0, time.UTC)},
		{"1st monday of jan 09:00", "", time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC)},
		{"1,20 of month 09:00", "", time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)},
	}

	for _, tc := range cases {
		sched, loc, err := parseSchedule(tc.schedule, tc.tz)
		if err != nil {
			t.Fatalf("parseSchedule(%q): %v", tc.schedule, err)
		}

		got, ok := sched.nextFire(now, loc)
		if !ok || !got.Equal(tc.want) {
			t.Errorf("%q in %q: next = %v (ok=%v), want %v", tc.schedule, tc.tz, got.UTC(), ok, tc.want)
		}
	}
}

// TestNextFireNeverMatches confirms a schedule naming an impossible date has no
// next run rather than looping forever.
func TestNextFireNeverMatches(t *testing.T) {
	sched, loc, err := parseSchedule("0 0 30 2 *", "")
	if err != nil {
		t.Fatalf("parseSchedule: %v", err)
	}

	if got, ok := sched.nextFire(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), loc); ok {
		t.Fatalf("next = %v, want no match for February 30", got)
	}
}

// TestParseScheduleEdgeForms covers accepted spellings at the edges of each
// field and the forms that differ between cron dialects.
func TestParseScheduleEdgeForms(t *testing.T) {
	accept := []struct{ schedule, tz string }{
		{"0 0 1 1 0", ""},                 // lowest value of every field
		{"59 23 31 12 6", ""},             // highest value of every field
		{"0 0 * * 0-7", ""},               // a weekday range ending on the Sunday alias
		{"5/15 * * * *", ""},              // N/STEP runs from N to the end of the field
		{"1-10/3,20,40-45 * * * *", ""},   // stepped range, single value and range in one list
		{"0 0 * jan,Feb,MAR mon-fri", ""}, // names are case-insensitive
		{"  0   9 * * *  ", ""},           // extra whitespace between fields
		{"0 9 * * *", "UTC"},
		{"0 9 * * *", "Etc/UTC"},      // Terraform's default time_zone
		{"0 9 * * *", "Asia/Kolkata"}, // a half-hour offset zone
		{"EVERY 5 MINUTES", ""},       // English-like schedules are case-insensitive
		{"every 1 hours from 22:00 to 02:00", ""},
		{"first,fifth sunday of december 23:59", ""},
		{"every saturday,sunday of jan,dec 00:00", ""},
		{"", ""}, // an empty schedule is left for the caller
	}

	for _, tc := range accept {
		if _, _, err := parseSchedule(tc.schedule, tc.tz); err != nil {
			t.Errorf("parseSchedule(%q, %q) = %v, want accepted", tc.schedule, tc.tz, err)
		}
	}

	reject := []string{
		"0 0 * * MON-SUN", // names out of order (Sunday is 0)
		"0 0 * DEC-JAN *", // month names out of order
		"0 0 * * MONDAY",  // cron takes three-letter names only
		"-1 * * * *",      // negative value
		"1- * * * *",      // open range
		"*/x * * * *",     // non-numeric step
		"* * * * * *",     // six fields
		"0 0 ? * MON",     // ? is not unix-cron
		"0 0 * * MON#2",   // # is not unix-cron
		"0 0 LW * *",      // L/W are not unix-cron
		"@daily",          // macros are not documented by Cloud Scheduler
		"every 5 seconds", // seconds are not an interval unit
		"every five minutes",
		"every 2 hours synchronised",
		"every monday",        // custom interval needs a time
		"every monday 9:0",    // minutes need two digits
		"every monday 123:00", // hours take at most two digits
		"every monday 09:60",
		"32 of month 09:00",
		"1st monday of smarch 09:00",
		"1th monday 09:00", // wrong ordinal suffix
	}

	for _, s := range reject {
		if _, _, err := parseSchedule(s, ""); err == nil {
			t.Errorf("parseSchedule(%q) accepted, want rejected", s)
		}
	}
}

// TestNextFireEdges covers the day-of-month/day-of-week rule, the Sunday alias,
// month and year rollover, and daylight-saving changes.
func TestNextFireEdges(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}

	utc := func(y int, mo time.Month, d, h, mi int) time.Time { return time.Date(y, mo, d, h, mi, 0, 0, time.UTC) }

	cases := []struct {
		name, schedule, tz string
		after, want        time.Time
	}{
		{"sunday as 7", "0 12 * * 7", "", utc(2026, 12, 16, 0, 0), utc(2026, 12, 20, 12, 0)},
		{"dow restricted, dom star", "0 0 * * FRI", "", utc(2026, 12, 16, 0, 0), utc(2026, 12, 18, 0, 0)},
		{"dom restricted, dow star", "0 0 18 * *", "", utc(2026, 12, 16, 0, 0), utc(2026, 12, 18, 0, 0)},
		{"stepped dom is restricted", "0 0 */10 * MON", "", utc(2026, 12, 16, 0, 0), utc(2026, 12, 21, 0, 0)},
		{"exact minute is not repeated", "30 10 * * *", "", utc(2026, 12, 16, 10, 30), utc(2026, 12, 17, 10, 30)},
		{"year rollover", "0 0 1 1 *", "", utc(2026, 12, 31, 23, 59), utc(2027, 1, 1, 0, 0)},
		{"month without day 31 is skipped", "0 0 31 * *", "", utc(2027, 4, 1, 0, 0), utc(2027, 5, 31, 0, 0)},
		{"half-hour zone", "0 9 * * *", "Asia/Kolkata", utc(2026, 12, 16, 0, 0), utc(2026, 12, 16, 3, 30)},
		// 2:30 does not exist on 14 Mar 2027 in New York; the next run is the 15th.
		{"spring forward gap", "30 2 * * *", "America/New_York",
			time.Date(2027, 3, 14, 0, 0, 0, 0, ny), time.Date(2027, 3, 15, 2, 30, 0, 0, ny)},
		// 1:30 happens twice on 7 Nov 2027; the first (EDT) is taken.
		{"fall back repeat", "30 1 * * *", "America/New_York",
			time.Date(2027, 11, 7, 0, 0, 0, 0, ny), utc(2027, 11, 7, 5, 30)},
		{"groc next day when past window", "every 30 minutes from 09:00 to 10:00", "",
			utc(2026, 12, 16, 10, 0), utc(2026, 12, 17, 9, 0)},
		{"groc last weekday ordinal", "fifth wednesday of month 08:00", "",
			utc(2026, 12, 16, 0, 0), utc(2026, 12, 30, 8, 0)},
		{"groc day numbers skip short months", "31 of month 00:00", "",
			utc(2027, 4, 1, 0, 0), utc(2027, 5, 31, 0, 0)},
	}

	for _, tc := range cases {
		sched, loc, err := parseSchedule(tc.schedule, tc.tz)
		if err != nil {
			t.Fatalf("%s: parseSchedule(%q): %v", tc.name, tc.schedule, err)
		}

		got, ok := sched.nextFire(tc.after, loc)
		if !ok || !got.Equal(tc.want) {
			t.Errorf("%s: next = %v (ok=%v), want %v", tc.name, got.UTC(), ok, tc.want.UTC())
		}
	}
}

// TestNextFireTerminatesAcrossDSTGaps guards against the search stepping
// backwards when a wall-clock time falls in a daylight-saving gap, including
// zones whose clocks jump at midnight. Each call must return a later time.
func TestNextFireTerminatesAcrossDSTGaps(t *testing.T) {
	zones := []string{"America/New_York", "America/Santiago", "America/Havana", "Australia/Lord_Howe", "Europe/London"}
	schedules := []string{"0 0 * * *", "30 2 * * *", "*/7 * * * *", "0 * * * *", "every day 00:00", "every 3 hours synchronized"}

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	for _, zone := range zones {
		for _, expr := range schedules {
			sched, loc, err := parseSchedule(expr, zone)
			if err != nil {
				t.Fatalf("parseSchedule(%q, %s): %v", expr, zone, err)
			}

			// Walk a year of next-fire calls 6 hours apart; each must move forward.
			for after := start; after.Before(start.AddDate(1, 0, 0)); after = after.Add(6 * time.Hour) {
				next, ok := sched.nextFire(after, loc)
				if !ok || !next.After(after) {
					t.Fatalf("%q in %s after %v: next = %v ok=%v, want a later time", expr, zone, after, next, ok)
				}
			}
		}
	}
}

// TestScheduleInputLimits covers overflow, signs, the synchronized rule,
// overnight windows, interval caps and ordinal suffixes.
func TestScheduleInputLimits(t *testing.T) {
	reject := []string{
		"every 4611686018427387904 hours", // would overflow N*unit to 0 and loop forever
		"every 9999999 hours",             // longer than the one-year cap
		"every 5 hours synchronized",      // synchronized must divide 24 hours
		"every 7 minutes synchronized",
		"+5 * * * *", // signed numbers
		"*/+5 * * * *",
		"every +5 minutes",
		"every 5 minutes from +9:00 to 10:00",
		"1,+5 of month 09:00",
		"21th monday 09:00", // wrong ordinal suffixes
		"11st monday 09:00",
		"0000000000 * * * *", // overlong number
	}

	for _, s := range reject {
		if _, _, err := parseSchedule(s, ""); err == nil {
			t.Errorf("parseSchedule(%q) accepted, want rejected", s)
		}
	}

	accept := []string{
		"every 8 hours synchronized",
		"every 15 minutes synchronized",
		"every 24 hours synchronized",
		"every 48 hours",
		"every 1 hours from 22:00 to 02:00",
		"11th,12th,13th,21st,22nd,23rd,31st monday 09:00",
		"twentyfirst,thirtyfirst sunday of month 09:00",
	}

	for _, s := range accept {
		if _, _, err := parseSchedule(s, ""); err != nil {
			t.Errorf("parseSchedule(%q) = %v, want accepted", s, err)
		}
	}
}

// TestGrocWallClockAndWindows: English-like times stay on the wall clock across
// daylight-saving changes, overnight windows run past midnight, and leap days
// eight years apart are found.
func TestGrocWallClockAndWindows(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}

	utc := func(y int, mo time.Month, d, h, mi int) time.Time { return time.Date(y, mo, d, h, mi, 0, 0, time.UTC) }

	cases := []struct {
		name, schedule, tz string
		after, want        time.Time
	}{
		// 14 Mar 2027 (spring forward): 09:00 EDT is 13:00 UTC.
		{"day form on spring-forward day", "every day 09:00", "America/New_York",
			time.Date(2027, 3, 14, 0, 0, 0, 0, ny), utc(2027, 3, 14, 13, 0)},
		// 7 Nov 2027 (fall back): 09:00 EST is 14:00 UTC.
		{"day form on fall-back day", "every sunday 09:00", "America/New_York",
			time.Date(2027, 11, 7, 0, 0, 0, 0, ny), utc(2027, 11, 7, 14, 0)},
		{"window on spring-forward day", "every 1 hours from 08:00 to 10:00", "America/New_York",
			time.Date(2027, 3, 14, 0, 0, 0, 0, ny), utc(2027, 3, 14, 12, 0)},
		{"overnight window late evening", "every 1 hours from 22:00 to 02:00", "",
			utc(2026, 12, 16, 23, 30), utc(2026, 12, 17, 0, 0)},
		{"overnight window after midnight", "every 1 hours from 22:00 to 02:00", "",
			utc(2026, 12, 17, 1, 30), utc(2026, 12, 17, 2, 0)},
		{"overnight window closed", "every 1 hours from 22:00 to 02:00", "",
			utc(2026, 12, 17, 2, 30), utc(2026, 12, 17, 22, 0)},
		{"long interval runs at the window start", "every 48 hours", "",
			utc(2026, 12, 16, 10, 0), utc(2026, 12, 17, 0, 0)},
		{"leap day eight years apart", "0 0 29 2 *", "",
			utc(2096, 3, 1, 0, 0), utc(2104, 2, 29, 0, 0)},
		{"ordinal in a named month rolls to next year", "1st monday of jan 09:00", "",
			utc(2027, 1, 5, 0, 0), utc(2028, 1, 3, 9, 0)},
	}

	for _, tc := range cases {
		sched, loc, err := parseSchedule(tc.schedule, tc.tz)
		if err != nil {
			t.Fatalf("%s: parseSchedule(%q): %v", tc.name, tc.schedule, err)
		}

		got, ok := sched.nextFire(tc.after, loc)
		if !ok || !got.Equal(tc.want) {
			t.Errorf("%s: next = %v (ok=%v), want %v", tc.name, got.UTC(), ok, tc.want.UTC())
		}
	}

	// A sixth Monday never exists, so there is no next run, and the search ends.
	sched, loc, err := parseSchedule("6th monday 09:00", "")
	if err != nil {
		t.Fatalf("parseSchedule(6th monday): %v", err)
	}

	if got, ok := sched.nextFire(utc(2026, 1, 1, 0, 0), loc); ok {
		t.Fatalf("6th monday next = %v, want none", got)
	}
}

// TestGoogleGrocExamples accepts every English-like example on Google's cron
// format page, and each has a later next run.
// https://cloud.google.com/scheduler/docs/configuring/cron-job-schedules
func TestGoogleGrocExamples(t *testing.T) {
	examples := []string{
		"03 of month 12:34",
		"1,3,4,7,11,18,29 of jan,jul 12:34",
		"1st friday of quarter 9:00",
		"1st,third monday of month 04:00",
		"2nd,3rd tue,wed,thu of feb,aug 13:50",
		"every 336 hours",
		"every 48 hours",
		"every 5 minutes",
		"every 60 minutes on mon,wed",
		"every day 09:00",
		"every minute",
		"every sun,tue,thu 9:00",
		"every wed of december 00:00",
		"first sunday of month 12:00",
		"second,4th tue,thursday of 3rd month of quarter 18:30",
	}

	now := time.Date(2026, 12, 16, 10, 7, 30, 0, time.UTC)

	for _, s := range examples {
		sched, loc, err := parseSchedule(s, "")
		if err != nil {
			t.Errorf("parseSchedule(%q) = %v, want accepted", s, err)
			continue
		}

		if next, ok := sched.nextFire(now, loc); !ok || !next.After(now) {
			t.Errorf("%q: next = %v ok=%v, want a later run", s, next, ok)
		}
	}
}

// TestGrocExtendedForms checks the next run for the quarter, "on WEEKDAYS",
// implied-one and H:MM forms, and rejects malformed variants of them.
func TestGrocExtendedForms(t *testing.T) {
	// Wednesday 2026-12-16 10:07:30 UTC.
	now := time.Date(2026, 12, 16, 10, 7, 30, 0, time.UTC)
	utc := func(y int, mo time.Month, d, h, mi int) time.Time { return time.Date(y, mo, d, h, mi, 0, 0, time.UTC) }

	cases := []struct {
		schedule string
		want     time.Time
	}{
		{"every minute", utc(2026, 12, 16, 10, 8)},
		{"every hour", utc(2026, 12, 16, 11, 0)},
		{"every 60 minutes on mon,wed", utc(2026, 12, 16, 11, 0)},
		{"every 60 minutes on mon,fri", utc(2026, 12, 18, 0, 0)},
		{"every 2 hours synchronized on sat", utc(2026, 12, 19, 0, 0)},
		{"every sun,tue,thu 9:00", utc(2026, 12, 17, 9, 0)},
		// "quarter" is the first month of each quarter, so January is next.
		{"1st friday of quarter 9:00", utc(2027, 1, 1, 9, 0)},
		// The 3rd month of each quarter is Mar, Jun, Sep, Dec; the 4th Tuesday of Dec 2026 is the 22nd.
		{"second,4th tue,thursday of 3rd month of quarter 18:30", utc(2026, 12, 22, 18, 30)},
		{"03 of month 12:34", utc(2027, 1, 3, 12, 34)},
		{"every wed of december 00:00", utc(2026, 12, 23, 0, 0)},
	}

	for _, tc := range cases {
		sched, loc, err := parseSchedule(tc.schedule, "")
		if err != nil {
			t.Fatalf("parseSchedule(%q): %v", tc.schedule, err)
		}

		got, ok := sched.nextFire(now, loc)
		if !ok || !got.Equal(tc.want) {
			t.Errorf("%q: next = %v (ok=%v), want %v", tc.schedule, got.UTC(), ok, tc.want)
		}
	}

	bad := []string{
		"every minute on",
		"every 5 minutes on funday",
		"every minutes",
		"every 5 minutes on mon on tue",
		"1st friday of 4th month of quarter 9:00",
		"1st friday of quarter month 9:00",
		"1st friday of 1st month of year 9:00",
	}

	for _, s := range bad {
		if _, _, err := parseSchedule(s, ""); err == nil {
			t.Errorf("parseSchedule(%q) accepted, want rejected", s)
		}
	}
}

// TestGrocDaylightSaving: English-like run times inside a spring-forward gap
// are skipped as cron skips them, plain intervals step in elapsed time through
// the repeated fall-back hour, and long intervals stay evenly spaced.
func TestGrocDaylightSaving(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}

	est := time.FixedZone("EST", -5*60*60)

	cases := []struct {
		name, schedule string
		after, want    time.Time
	}{
		{"day form in the gap skips the day", "every day 02:30",
			time.Date(2027, 3, 14, 0, 0, 0, 0, ny), time.Date(2027, 3, 15, 2, 30, 0, 0, ny)},
		{"window slot in the gap is skipped", "every 30 minutes from 01:30 to 03:30",
			time.Date(2027, 3, 14, 1, 45, 0, 0, ny), time.Date(2027, 3, 14, 3, 0, 0, 0, ny)},
		// 01:02 EST on 7 Nov 2027 is the second 1 a.m. hour; the next 5-minute run is 01:05 EST.
		{"plain interval in the repeated hour", "every 5 minutes",
			time.Date(2027, 11, 7, 1, 2, 0, 0, est), time.Date(2027, 11, 7, 1, 5, 0, 0, est)},
	}

	for _, tc := range cases {
		sched, loc, err := parseSchedule(tc.schedule, "America/New_York")
		if err != nil {
			t.Fatalf("%s: parseSchedule: %v", tc.name, err)
		}

		got, ok := sched.nextFire(tc.after, loc)
		if !ok || !got.Equal(tc.want) {
			t.Errorf("%s: next = %v (ok=%v), want %v", tc.name, got, ok, tc.want)
		}
	}

	for _, expr := range []string{"every 48 hours", "every 336 hours", "every 527040 minutes"} {
		sched, loc, err := parseSchedule(expr, "America/New_York")
		if err != nil {
			t.Fatalf("parseSchedule(%q): %v", expr, err)
		}

		iv, ok := sched.(*grocInterval)
		if !ok {
			t.Fatalf("%q parsed as %T, want an interval", expr, sched)
		}

		first, ok1 := sched.nextFire(time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC), loc)
		second, ok2 := sched.nextFire(first, loc)

		if !ok1 || !ok2 || second.Sub(first) != time.Duration(iv.every)*time.Minute {
			t.Errorf("%q: runs %v then %v, want %d minutes apart", expr, first, second, iv.every)
		}
	}
}

// TestPlainIntervalsAlignInEveryZone: plain intervals land on the local hour
// (and whole-day intervals on local midnight) in zones whose offset changed
// after 1970 or is not a whole hour, and "on WEEKDAYS" works with whole-week
// intervals.
func TestPlainIntervalsAlignInEveryZone(t *testing.T) {
	zones := []string{"Asia/Singapore", "Africa/Monrovia", "Asia/Kathmandu", "Pacific/Kiritimati", "Asia/Kolkata",
		"Australia/Lord_Howe", "America/Santiago", "America/New_York", "Pacific/Apia"}
	start := time.Date(2026, 12, 16, 10, 7, 30, 0, time.UTC)

	for _, zone := range zones {
		for _, tc := range []struct {
			expr         string
			wantMinute   int
			wantMidnight bool
		}{
			{"every 1 hours", 0, false},
			{"every 30 minutes", -1, false},
			{"every 48 hours", 0, true},
			{"every 168 hours on tue", 0, true},
		} {
			sched, loc, err := parseSchedule(tc.expr, zone)
			if err != nil {
				t.Fatalf("parseSchedule(%q, %s): %v", tc.expr, zone, err)
			}

			after := start
			for i := 0; i < 5; i++ {
				next, ok := sched.nextFire(after, loc)
				if !ok || !next.After(after) {
					t.Fatalf("%q in %s after %v: next = %v ok=%v", tc.expr, zone, after, next, ok)
				}

				local := next.In(loc)
				if local.Second() != 0 || local.Minute()%30 != 0 || (tc.wantMinute >= 0 && local.Minute() != tc.wantMinute) {
					t.Errorf("%q in %s: run at %v, not on the local hour or half hour", tc.expr, zone, local)
				}

				if tc.wantMidnight && (local.Hour() != 0 || local.Minute() != 0) && !midnightInGap(local) {
					t.Errorf("%q in %s: run at %v, want local midnight", tc.expr, zone, local)
				}

				if tc.expr == "every 168 hours on tue" && local.Weekday() != time.Tuesday {
					t.Errorf("%q in %s: run on %v, want Tuesday", tc.expr, zone, local.Weekday())
				}

				after = next
			}
		}
	}

	// A non-whole-day interval longer than a day stays evenly spaced.
	sched, loc, err := parseSchedule("every 25 hours", "Asia/Singapore")
	if err != nil {
		t.Fatalf("parseSchedule: %v", err)
	}

	first, _ := sched.nextFire(start, loc)
	second, _ := sched.nextFire(first, loc)

	if second.Sub(first) != 25*time.Hour || first.In(loc).Minute() != 0 {
		t.Errorf("every 25 hours: %v then %v", first.In(loc), second.In(loc))
	}
}

// midnightInGap reports whether t is the first instant of a day whose midnight
// does not exist (a daylight-saving change at 00:00).
func midnightInGap(t time.Time) bool {
	m := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
	return m.Day() != t.Day() || m.Hour() != 0
}

// TestLongIntervalsAndDayBoundaries covers long intervals in zones whose offset
// changed after 2000, whole-day intervals on 25-hour days, dates whose
// midnight repeats or does not exist, times before the anchor date, and the
// first occurrence of a repeated wall-clock time.
func TestLongIntervalsAndDayBoundaries(t *testing.T) {
	start := time.Date(2026, 12, 16, 10, 7, 30, 0, time.UTC)

	for _, zone := range []string{"Asia/Colombo", "Pacific/Norfolk", "America/Caracas", "Asia/Pyongyang", "Asia/Singapore"} {
		for _, expr := range []string{"every 25 hours", "every 36 hours", "every 2000 minutes"} {
			sched, loc, err := parseSchedule(expr, zone)
			if err != nil {
				t.Fatalf("parseSchedule(%q, %s): %v", expr, zone, err)
			}

			next, ok := sched.nextFire(start, loc)
			step := time.Duration(sched.(*grocInterval).every) * time.Minute
			localMidnight := time.Date(2000, 1, 2, 0, 0, 0, 0, time.FixedZone("", offsetOf(next, loc)))

			// The run is a whole number of steps from local midnight of the anchor date.
			if !ok || !next.After(start) || next.Sub(localMidnight)%step != 0 {
				t.Errorf("%q in %s: next = %v ok=%v, want a whole step from local midnight", expr, zone, next.In(loc), ok)
			}
		}
	}

	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}

	// 7 Nov 2027 has 25 hours in New York; "every 24 hours" stays at midnight.
	sched, loc, err := parseSchedule("every 24 hours", "America/New_York")
	if err != nil {
		t.Fatalf("parseSchedule: %v", err)
	}

	if got, _ := sched.nextFire(time.Date(2027, 11, 7, 12, 0, 0, 0, ny), loc); !got.Equal(time.Date(2027, 11, 8, 0, 0, 0, 0, ny)) {
		t.Errorf("every 24 hours across fall-back = %v, want 2027-11-08 00:00 local", got.In(ny))
	}

	// A FakeClock before the anchor date still gets the next run, not the one after it.
	sched, loc, err = parseSchedule("every 25 hours", "")
	if err != nil {
		t.Fatalf("parseSchedule: %v", err)
	}

	before := time.Date(1999, 12, 31, 0, 0, 0, 0, time.UTC)
	if got, _ := sched.nextFire(before, loc); !got.Equal(time.Date(1999, 12, 31, 23, 0, 0, 0, time.UTC)) {
		t.Errorf("every 25 hours before the anchor = %v, want 1999-12-31 23:00 UTC (anchor minus 25 hours)", got)
	}

	// Berlin repeats 02:00-03:00 on 31 Oct 2027; the first 02:30 (CEST, 00:30 UTC) is used.
	sched, loc, err = parseSchedule("every day 02:30", "Europe/Berlin")
	if err != nil {
		t.Fatalf("parseSchedule: %v", err)
	}

	berlinAfter := time.Date(2027, 10, 30, 23, 0, 0, 0, time.UTC)
	berlinWant := time.Date(2027, 10, 31, 0, 30, 0, 0, time.UTC)

	if got, _ := sched.nextFire(berlinAfter, loc); !got.Equal(berlinWant) {
		t.Errorf("Berlin repeated 02:30 = %v, want the first occurrence 00:30 UTC", got)
	}
}

// TestStartOfDay covers a repeated midnight (Gaza, 29 Oct 2021), a skipped
// date (Apia, 30 Dec 2011) and a midnight inside a gap (Santiago, 2026).
func TestStartOfDay(t *testing.T) {
	gaza, err := time.LoadLocation("Asia/Gaza")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}

	got := startOfDay(2021, time.October, 29, gaza)
	if l := got.In(gaza); l.Day() != 29 || l.Hour() != 0 || got.Add(-time.Minute).In(gaza).Day() == 29 {
		t.Errorf("Gaza repeated midnight: start = %v, want the first 00:00 of the 29th", l)
	}

	apia, err := time.LoadLocation("Pacific/Apia")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}

	if got := startOfDay(2011, time.December, 30, apia).In(apia); got.Month() != time.December || got.Day() != 31 || got.Hour() != 0 {
		t.Errorf("Apia skipped date: start = %v, want 2011-12-31 00:00 local", got)
	}

	santiago, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}

	// Chile moves clocks forward at 24:00 on the first Saturday of September.
	for d := 1; d <= 10; d++ {
		got := startOfDay(2026, time.September, d, santiago)
		if l := got.In(santiago); l.Day() != d || got.Add(-time.Minute).In(santiago).Day() == d {
			t.Errorf("Santiago %d Sep 2026: start = %v, want the first instant of the day", d, l)
		}
	}
}

// offsetOf returns t's UTC offset in loc, in seconds.
func offsetOf(t time.Time, loc *time.Location) int {
	_, off := t.In(loc).Zone()
	return off
}

// TestTwoHourFallBackUsesFirstOccurrence: Antarctica/Troll moves its clocks
// back two hours each October; a day form in the repeated period uses its
// first occurrence, and so does a repeated midnight.
func TestTwoHourFallBackUsesFirstOccurrence(t *testing.T) {
	sched, loc, err := parseSchedule("every day 01:30", "Antarctica/Troll")
	if err != nil {
		t.Fatalf("parseSchedule: %v", err)
	}

	after := time.Date(2027, 10, 30, 12, 0, 0, 0, time.UTC)
	want := time.Date(2027, 10, 30, 23, 30, 0, 0, time.UTC) // 01:30 at UTC+2, before the clocks go back

	if got, ok := sched.nextFire(after, loc); !ok || !got.Equal(want) {
		t.Errorf("Troll 01:30 on fall-back day = %v ok=%v, want %v", got, ok, want)
	}

	// Pacific/Apia and New York are covered elsewhere; a zone with no repeat
	// at t gives no earlier instant.
	if e := earlierRepeat(time.Date(2027, 6, 1, 12, 0, 0, 0, time.UTC), loc); !e.IsZero() {
		t.Errorf("earlierRepeat outside a repeat = %v, want zero", e)
	}
}
