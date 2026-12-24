package scheduler

import (
	"time"
	// Embed the tz database so time zone validation does not depend on the
	// host: a release binary on a machine without zone data (e.g. Windows
	// without a Go install) would otherwise reject every non-UTC zone.
	_ "time/tzdata"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/cron"
	"github.com/stackshy/cloudemu/v2/services/scheduler/driver"
)

// scheduleInvalidMessage is the INVALID_ARGUMENT detail Cloud Scheduler returns
// when a job's schedule or time zone cannot be parsed.
const scheduleInvalidMessage = "Schedule or time zone is invalid."

// fireSchedule is a parsed schedule (unix-cron or English-like) that can say
// when it next fires.
type fireSchedule interface {
	nextFire(after time.Time, loc *time.Location) (time.Time, bool)
}

// cronSchedule is a unix-cron fireSchedule.
type cronSchedule struct{ *cron.Schedule }

func (c cronSchedule) nextFire(after time.Time, loc *time.Location) (time.Time, bool) {
	return c.Next(after, loc)
}

// parseSchedule parses a job's schedule and time zone. An empty time zone means
// UTC. An empty schedule yields a nil fireSchedule and no error, so a job
// without one keeps its previous behavior.
func parseSchedule(expr, tz string) (fireSchedule, *time.Location, error) {
	loc, ok := loadTimeZone(tz)
	if !ok {
		return nil, nil, errScheduleInvalid()
	}

	if expr == "" {
		return nil, loc, nil
	}

	if c, ok := cron.Parse(expr); ok {
		return cronSchedule{c}, loc, nil
	}

	if g, ok := parseGroc(expr); ok {
		return g, loc, nil
	}

	return nil, nil, errScheduleInvalid()
}

// loadTimeZone resolves a tz database name. "Local" names the emulator host's
// zone, not a tz database entry, so it is rejected like any unknown name.
func loadTimeZone(tz string) (*time.Location, bool) {
	if tz == "" {
		return time.UTC, true
	}

	if tz == "Local" {
		return nil, false
	}

	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, false
	}

	return loc, true
}

// validateSchedule checks a job's schedule and time zone.
func validateSchedule(expr, tz string) error {
	_, _, err := parseSchedule(expr, tz)
	return err
}

func errScheduleInvalid() error {
	return cerrors.New(cerrors.InvalidArgument, scheduleInvalidMessage)
}

// nextScheduleTime returns when an ENABLED job next fires after now, or the
// zero time for a paused or disabled job, a job without a schedule, or a
// schedule that never matches.
func nextScheduleTime(j *driver.Job, now time.Time) time.Time {
	if j.State != driver.StateEnabled {
		return time.Time{}
	}

	sched, loc, err := parseSchedule(j.Schedule, j.TimeZone)
	if err != nil || sched == nil {
		return time.Time{}
	}

	next, ok := sched.nextFire(now, loc)
	if !ok {
		return time.Time{}
	}

	return next.UTC()
}
