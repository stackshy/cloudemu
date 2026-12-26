package eventbridgescheduler

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/services/eventbridgescheduler/driver"
)

// CreateSchedule creates a schedule inside its (defaulted) group with a stable
// arn and creation timestamp. The group must exist; the target,
// flexible-time-window and start/end dates are carried verbatim. A repeated
// ClientToken within the dedup window returns the schedule already created for
// it (as it reads now, after any update) instead of hitting the already-exists
// check. A retried create resends the same group+name and would otherwise get
// a spurious ConflictException instead of its original result. The token is
// scoped to the group+name it was sent for and only replays while that
// schedule still exists.
func (m *Mock) CreateSchedule(ctx context.Context, in *driver.ScheduleInput) (*driver.Schedule, error) {
	if err := validateScheduleInput(in); err != nil {
		return nil, err
	}

	now := m.now()
	group := resolveGroup(in.GroupName)
	key := scheduleKey(group, in.Name)

	return idempotency.Do(ctx, m.scheduleTokens, idempotency.Scoped(in.ClientToken, key), now,
		func(ctx context.Context, _ string) (*driver.Schedule, error) {
			return m.GetSchedule(ctx, group, in.Name)
		},
		func() (*driver.Schedule, error) {
			if !m.groupExists(group) {
				return nil, notFound("schedule group %q does not exist", group)
			}

			sched := m.buildSchedule(in, group, now, now)
			if !m.schedules.SetIfAbsent(key, sched) {
				return nil, conflict("schedule %q already exists in group %q", in.Name, group)
			}

			out := copySchedule(&sched)

			return &out, nil
		},
		func(*driver.Schedule) string { return key })
}

// GetSchedule returns a copy of the schedule. The stored computed fields are
// returned unchanged so repeated reads never drift.
func (m *Mock) GetSchedule(_ context.Context, group, name string) (*driver.Schedule, error) {
	group = resolveGroup(group)

	s, ok := m.schedules.Get(scheduleKey(group, name))
	if !ok {
		return nil, notFound("schedule %q does not exist in group %q", name, group)
	}

	out := copySchedule(&s)

	return &out, nil
}

// UpdateSchedule replaces the schedule with the supplied definition (PUT
// semantics). The arn and creation timestamp are preserved; the last
// modification timestamp is bumped.
func (m *Mock) UpdateSchedule(_ context.Context, in *driver.ScheduleInput) (*driver.Schedule, error) {
	if err := validateScheduleInput(in); err != nil {
		return nil, err
	}

	group := resolveGroup(in.GroupName)
	key := scheduleKey(group, in.Name)

	existing, ok := m.schedules.Get(key)
	if !ok {
		return nil, notFound("schedule %q does not exist in group %q", in.Name, group)
	}

	sched := m.buildSchedule(in, group, existing.CreationDate, m.now())
	m.schedules.Set(key, sched)

	out := copySchedule(&sched)

	return &out, nil
}

// DeleteSchedule removes a schedule. A subsequent GetSchedule yields
// ResourceNotFoundException so an IaC delete waiter completes.
func (m *Mock) DeleteSchedule(_ context.Context, group, name string) error {
	group = resolveGroup(group)

	key := scheduleKey(group, name)
	if !m.schedules.Delete(key) {
		return notFound("schedule %q does not exist in group %q", name, group)
	}

	// The token's id is the name-derived key, so drop it: a same-name schedule
	// created later by another request must not replay to this token.
	m.scheduleTokens.Forget(key)

	return nil
}

// ListSchedules returns a deterministic page of schedule summaries ordered by
// key, filtered by group, name prefix and state.
func (m *Mock) ListSchedules(_ context.Context, f driver.ScheduleFilter) (schedules []driver.Schedule, nextToken string, err error) {
	stored := m.schedules.SortedValues()

	var matched []driver.Schedule

	for i := range stored {
		s := &stored[i]

		if f.GroupName != "" && s.GroupName != f.GroupName {
			continue
		}

		if !hasPrefix(s.Name, f.NamePrefix) {
			continue
		}

		if f.State != "" && s.State != f.State {
			continue
		}

		matched = append(matched, *s)
	}

	start, end, next, err := paginate(len(matched), f.Page)
	if err != nil {
		return nil, "", err
	}

	out := make([]driver.Schedule, 0, end-start)
	for i := start; i < end; i++ {
		out = append(out, copySchedule(&matched[i]))
	}

	return out, next, nil
}

// buildSchedule assembles a stored schedule from an input and the create/modify
// timestamps, minting the stable arn and defaulting the state to ENABLED and the
// timezone to UTC.
func (m *Mock) buildSchedule(in *driver.ScheduleInput, group string, created, modified time.Time) driver.Schedule {
	state := in.State
	if state == "" {
		state = driver.ScheduleEnabled
	}

	timezone := in.ScheduleExpressionTimezone
	if timezone == "" {
		timezone = defaultTimezone
	}

	return driver.Schedule{
		Name:                       in.Name,
		GroupName:                  group,
		Arn:                        m.scheduleARN(group, in.Name),
		ActionAfterCompletion:      in.ActionAfterCompletion,
		Description:                in.Description,
		ScheduleExpression:         in.ScheduleExpression,
		ScheduleExpressionTimezone: timezone,
		State:                      state,
		KmsKeyArn:                  in.KmsKeyArn,
		StartDate:                  copyRaw(in.StartDate),
		EndDate:                    copyRaw(in.EndDate),
		FlexibleTimeWindow:         copyRaw(in.FlexibleTimeWindow),
		Target:                     copyRaw(in.Target),
		CreationDate:               created,
		LastModificationDate:       modified,
	}
}

// validateScheduleInput enforces the required fields shared by create and
// update.
func validateScheduleInput(in *driver.ScheduleInput) error {
	if in.Name == "" {
		return validation("schedule name is required")
	}

	if in.ScheduleExpression == "" {
		return validation("ScheduleExpression is required")
	}

	if err := validateScheduleExpression(in.ScheduleExpression); err != nil {
		return err
	}

	if len(in.FlexibleTimeWindow) == 0 {
		return validation("FlexibleTimeWindow is required")
	}

	if len(in.Target) == 0 {
		return validation("Target is required")
	}

	if err := validateEnums(in); err != nil {
		return err
	}

	return validateFlexibleTimeWindow(in.FlexibleTimeWindow)
}

// Bounds AWS puts on FlexibleTimeWindow.MaximumWindowInMinutes.
const (
	minFlexibleWindowMinutes = 1
	maxFlexibleWindowMinutes = 1440
)

// validateEnums checks the enum fields AWS validates on create and update. An
// empty value is left to its default.
func validateEnums(in *driver.ScheduleInput) error {
	switch in.State {
	case "", driver.ScheduleEnabled, driver.ScheduleDisabled:
	default:
		return validation("State %q is not one of ENABLED, DISABLED", in.State)
	}

	switch in.ActionAfterCompletion {
	case "", "NONE", "DELETE":
	default:
		return validation("ActionAfterCompletion %q is not one of NONE, DELETE", in.ActionAfterCompletion)
	}

	return nil
}

// validateFlexibleTimeWindow checks Mode is OFF or FLEXIBLE, and that FLEXIBLE
// names a MaximumWindowInMinutes within 1 to 1440.
func validateFlexibleTimeWindow(raw json.RawMessage) error {
	var w struct {
		Mode                   string `json:"Mode"`
		MaximumWindowInMinutes *int   `json:"MaximumWindowInMinutes"`
	}

	if err := json.Unmarshal(raw, &w); err != nil {
		return validation("FlexibleTimeWindow is not a valid object")
	}

	switch w.Mode {
	case "OFF":
		return nil
	case "FLEXIBLE":
	default:
		return validation("FlexibleTimeWindow.Mode %q is not one of OFF, FLEXIBLE", w.Mode)
	}

	if w.MaximumWindowInMinutes == nil {
		return validation("FlexibleTimeWindow.MaximumWindowInMinutes is required when Mode is FLEXIBLE")
	}

	if m := *w.MaximumWindowInMinutes; m < minFlexibleWindowMinutes || m > maxFlexibleWindowMinutes {
		return validation("FlexibleTimeWindow.MaximumWindowInMinutes %d is outside %d-%d",
			m, minFlexibleWindowMinutes, maxFlexibleWindowMinutes)
	}

	return nil
}

// defaultTimezone is the timezone of a schedule that names none.
const defaultTimezone = "UTC"

const (
	maxExpressionLength = 256
	rateFieldCount      = 2 // rate(value unit)
	cronFieldCount      = 6 // cron(minutes hours day-of-month month day-of-week year)
	atLayout            = "2006-01-02T15:04:05"
)

// validateScheduleExpression checks that expr is one of the three forms AWS
// takes: at(yyyy-mm-ddThh:mm:ss), rate(value unit) or cron(six fields). The
// values of the cron fields are not checked.
func validateScheduleExpression(expr string) error {
	name, rest, ok := strings.Cut(expr, "(")
	body, closed := strings.CutSuffix(rest, ")")

	valid := false

	if ok && closed && len(expr) <= maxExpressionLength {
		switch name {
		case "at":
			_, err := time.Parse(atLayout, body)
			valid = err == nil && len(body) == len(atLayout)
		case "rate":
			valid = validRate(body)
		case "cron":
			valid = len(strings.Fields(body)) == cronFieldCount
		}
	}

	if !valid {
		return validation("Invalid Schedule Expression %s.", expr)
	}

	return nil
}

// validRate reports whether body is a positive whole number and a unit. AWS
// documents singular and plural units without tying them to the value.
func validRate(body string) bool {
	fields := strings.Fields(body)
	if len(fields) != rateFieldCount {
		return false
	}

	if value, err := strconv.Atoi(fields[0]); err != nil || value < 1 {
		return false
	}

	switch fields[1] {
	case "minute", "minutes", "hour", "hours", "day", "days":
		return true
	default:
		return false
	}
}
