package redshift

import (
	"context"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// Scheduled action filter names.
const (
	filterClusterIdentifier = "cluster-identifier"
	filterIAMRole           = "iam-role"
)

// maxNextInvocations is how many upcoming runs a read lists. AWS does not
// document its own number.
const maxNextInvocations = 5

func errScheduledActionNotFound(name string) error {
	return newFault(cerrors.NotFound, "ScheduledActionNotFound", "scheduled action %q not found", name)
}

// CreateScheduledAction creates a scheduled action. It is enabled unless Enable
// is false.
func (m *Mock) CreateScheduledAction(
	ctx context.Context, name string, in rdbdriver.RedshiftScheduledActionInput,
) (*rdbdriver.RedshiftScheduledAction, error) {
	defer m.flushEvents(ctx)

	if name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "ScheduledActionName is required")
	}

	if err := validateTargetCount(in.Targets); err != nil {
		return nil, err
	}

	action := rdbdriver.RedshiftScheduledAction{Name: name, Enabled: true, HandledUntil: m.opts.Clock.Now().UTC()}
	applyScheduledAction(&action, &in)

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.scheduledActions.Has(name) {
		return nil, newFault(cerrors.AlreadyExists, "ScheduledActionAlreadyExists", "scheduled action %q already exists", name)
	}

	return m.storeScheduledActionLocked(&action, evScheduledCreated)
}

// ModifyScheduledAction changes the given fields of a scheduled action.
func (m *Mock) ModifyScheduledAction(
	ctx context.Context, name string, in rdbdriver.RedshiftScheduledActionInput,
) (*rdbdriver.RedshiftScheduledAction, error) {
	defer m.flushEvents(ctx)

	if err := validateTargetCount(in.Targets); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	action, ok := m.scheduledActions.Get(name)
	if !ok {
		return nil, errScheduledActionNotFound(name)
	}

	applyScheduledAction(&action, &in)
	// Runs the old settings would have made in the past are not made up for.
	action.HandledUntil = m.opts.Clock.Now().UTC()

	return m.storeScheduledActionLocked(&action, evScheduledModified)
}

// storeScheduledActionLocked checks and stores an action, records the event,
// and returns the read copy. The caller holds m.mu.
func (m *Mock) storeScheduledActionLocked(
	action *rdbdriver.RedshiftScheduledAction, event string,
) (*rdbdriver.RedshiftScheduledAction, error) {
	if err := m.validateScheduledActionLocked(action); err != nil {
		return nil, err
	}

	m.scheduledActions.Set(action.Name, *action)

	out := readScheduledAction(*action, m.opts.Clock.Now())

	first := ""
	if len(out.NextInvocations) > 0 {
		first = " The first invocation is scheduled at " + out.NextInvocations[0].Format(eventTimeLayout) + "."
	}

	m.recordEvent(event, action.Name, action.Name, first)

	return &out, nil
}

// DeleteScheduledAction deletes a scheduled action.
func (m *Mock) DeleteScheduledAction(ctx context.Context, name string) error {
	defer m.flushEvents(ctx)

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.scheduledActions.Delete(name) {
		return errScheduledActionNotFound(name)
	}

	m.recordEvent(evScheduledDeleted, name, name)

	return nil
}

// DescribeScheduledActions returns the matching actions sorted by name.
//
//nolint:gocritic // f is passed by value like the other inputs here.
func (m *Mock) DescribeScheduledActions(
	_ context.Context, f rdbdriver.RedshiftScheduledActionFilter,
) ([]rdbdriver.RedshiftScheduledAction, error) {
	if err := validateScheduledActionFilter(&f); err != nil {
		return nil, err
	}

	if f.Name != "" && !m.scheduledActions.Has(f.Name) {
		return nil, errScheduledActionNotFound(f.Name)
	}

	now := m.opts.Clock.Now()
	out := []rdbdriver.RedshiftScheduledAction{}

	for _, a := range m.scheduledActions.SortedValues() { //nolint:gocritic // rows are copied into the result anyway.
		if scheduledActionMatches(&f, &a, now) {
			out = append(out, readScheduledAction(a, now))
		}
	}

	return out, nil
}

func validateScheduledActionFilter(f *rdbdriver.RedshiftScheduledActionFilter) error {
	switch f.TargetType {
	case "", rdbdriver.RedshiftTargetPauseCluster, rdbdriver.RedshiftTargetResumeCluster, rdbdriver.RedshiftTargetResizeCluster:
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "invalid TargetActionType %q", f.TargetType)
	}

	for name := range f.Filters {
		if name != filterClusterIdentifier && name != filterIAMRole {
			return cerrors.Newf(cerrors.InvalidArgument, "invalid filter name %q", name)
		}
	}

	return nil
}

func scheduledActionMatches(f *rdbdriver.RedshiftScheduledActionFilter, a *rdbdriver.RedshiftScheduledAction, now time.Time) bool {
	if (f.Name != "" && f.Name != a.Name) || (f.TargetType != "" && f.TargetType != a.Target.Type) ||
		(f.Active != nil && *f.Active != a.Enabled) {
		return false
	}

	return matchesAny(f.Filters[filterClusterIdentifier], a.Target.ClusterID) &&
		matchesAny(f.Filters[filterIAMRole], a.IAMRole) && runsInWindow(f, a, now)
}

// runsInWindow reports whether an active action runs between the filter's start
// and end times. With neither set every action matches.
func runsInWindow(f *rdbdriver.RedshiftScheduledActionFilter, a *rdbdriver.RedshiftScheduledAction, now time.Time) bool {
	if f.StartTime.IsZero() && f.EndTime.IsZero() {
		return true
	}

	from := f.StartTime
	if from.IsZero() {
		from = now
	}

	runs := invocations(a, from, 1)

	return a.Enabled && len(runs) > 0 && (f.EndTime.IsZero() || runs[0].Before(f.EndTime))
}

func applyScheduledAction(a *rdbdriver.RedshiftScheduledAction, in *rdbdriver.RedshiftScheduledActionInput) {
	if in.Schedule != nil {
		a.Schedule = *in.Schedule
	}

	if in.IAMRole != nil {
		a.IAMRole = *in.IAMRole
	}

	if in.Description != nil {
		a.Description = *in.Description
	}

	if in.StartTime != nil {
		a.StartTime = in.StartTime.UTC()
	}

	if in.EndTime != nil {
		a.EndTime = in.EndTime.UTC()
	}

	if in.Enable != nil {
		a.Enabled = *in.Enable
	}

	if len(in.Targets) > 0 {
		a.Target = cloneTarget(in.Targets[0])
		if a.Target.Resize != nil {
			a.Target.Resize.ClusterID = a.Target.ClusterID
		}
	}
}

func (m *Mock) validateScheduledActionLocked(a *rdbdriver.RedshiftScheduledAction) error {
	if _, err := parseSchedule(a.Schedule); err != nil {
		return err
	}

	if !a.StartTime.IsZero() && !a.EndTime.IsZero() && !a.StartTime.Before(a.EndTime) {
		return errInvalidSchedule(a.Schedule, "the start time must be before the end time")
	}

	if err := validateRoleARN(a.IAMRole); err != nil {
		return err
	}

	if err := validateTarget(&a.Target); err != nil {
		return err
	}

	if !m.clusters.Has(a.Target.ClusterID) {
		return errClusterNotFound(a.Target.ClusterID)
	}

	return nil
}

// validateTargetCount checks that at most one target action was given.
func validateTargetCount(targets []rdbdriver.RedshiftTargetAction) error {
	if len(targets) > 1 {
		return rdbdriver.NewParameterCombinationError("TargetAction takes exactly one of " +
			"PauseCluster, ResumeCluster or ResizeCluster")
	}

	return nil
}

func validateTarget(t *rdbdriver.RedshiftTargetAction) error {
	switch t.Type {
	case rdbdriver.RedshiftTargetPauseCluster, rdbdriver.RedshiftTargetResumeCluster:
		return nil
	case rdbdriver.RedshiftTargetResizeCluster:
		if t.Resize == nil {
			return newFault(cerrors.InvalidArgument, "InvalidScheduledAction", "a ResizeCluster action needs its resize settings")
		}

		if err := validateResize(t.Resize); err != nil {
			return newFault(cerrors.InvalidArgument, "InvalidScheduledAction", "the scheduled action is not valid: %s", cerrors.Message(err))
		}

		return nil
	default:
		return newFault(cerrors.InvalidArgument, "InvalidScheduledAction",
			"the target action must be one of PauseCluster, ResumeCluster or ResizeCluster")
	}
}

// invocations lists up to limit runs after the given time, within the action's
// start and end times.
func invocations(a *rdbdriver.RedshiftScheduledAction, after time.Time, limit int) []time.Time {
	s, err := parseSchedule(a.Schedule)
	if err != nil {
		return nil
	}

	// A run exactly at the start time counts.
	if start := a.StartTime.Add(-time.Nanosecond); !a.StartTime.IsZero() && start.After(after) {
		after = start
	}

	var out []time.Time

	for len(out) < limit {
		t, ok := s.next(after)
		if !ok || (!a.EndTime.IsZero() && t.After(a.EndTime)) {
			break
		}

		out = append(out, t)
		after = t
	}

	return out
}

// latestDue returns the last run in (HandledUntil, now].
func latestDue(a *rdbdriver.RedshiftScheduledAction, now time.Time) (time.Time, bool) {
	var (
		latest time.Time
		found  bool
	)

	for after := a.HandledUntil; ; after = latest {
		runs := invocations(a, after, 1)
		if len(runs) == 0 || runs[0].After(now) {
			return latest, found
		}

		latest, found = runs[0], true
	}
}

//nolint:gocritic // takes a value on purpose: it returns an independent copy.
func readScheduledAction(a rdbdriver.RedshiftScheduledAction, now time.Time) rdbdriver.RedshiftScheduledAction {
	a.Target = cloneTarget(a.Target)
	a.NextInvocations = nil

	if a.Enabled {
		a.NextInvocations = invocations(&a, now, maxNextInvocations)
	}

	return a
}

func cloneTarget(t rdbdriver.RedshiftTargetAction) rdbdriver.RedshiftTargetAction {
	if t.Resize != nil {
		resize := *t.Resize
		if resize.Classic != nil {
			classic := *resize.Classic
			resize.Classic = &classic
		}

		t.Resize = &resize
	}

	return t
}

type dueAction struct {
	name   string
	at     time.Time
	target rdbdriver.RedshiftTargetAction
}

// Tick runs the scheduled actions that are due and publishes event
// notifications that were waiting for their time. An action that missed several
// runs since the last tick runs once, and actions run in the order they were
// due. It has the config.Tickable signature and is called by the serve
// scheduler; library callers can call it with a FakeClock time.
func (m *Mock) Tick(ctx context.Context, now time.Time) bool {
	// Effects on other services run when Tick is done, so no lock is held then.
	ctx, done := lifecycle.Boundary(ctx)
	defer done()

	defer m.flushEvents(ctx)

	due := m.claimDueActions(now)

	for _, a := range due {
		event := evScheduledSucceeded
		if err := m.runTarget(ctx, &a.target); err != nil {
			event = evScheduledFailed
		}

		m.recordEvent(event, a.name, a.name)
	}

	return len(due) > 0
}

// claimDueActions returns the due runs and marks them handled under the lock,
// so two ticks never run the same one.
func (m *Mock) claimDueActions(now time.Time) []dueAction {
	m.mu.Lock()
	defer m.mu.Unlock()

	var due []dueAction

	for _, a := range m.scheduledActions.SortedValues() { //nolint:gocritic // the row is changed and stored back.
		if !a.Enabled {
			continue
		}

		at, ok := latestDue(&a, now)
		if !ok {
			continue
		}

		a.HandledUntil = at
		m.scheduledActions.Set(a.Name, a)

		due = append(due, dueAction{name: a.Name, at: at, target: cloneTarget(a.Target)})
	}

	slices.SortStableFunc(due, func(a, b dueAction) int {
		if c := a.at.Compare(b.at); c != 0 {
			return c
		}

		return strings.Compare(a.name, b.name)
	})

	return due
}

func (m *Mock) runTarget(ctx context.Context, t *rdbdriver.RedshiftTargetAction) error {
	var err error

	switch t.Type {
	case rdbdriver.RedshiftTargetPauseCluster:
		_, err = m.PauseCluster(ctx, t.ClusterID)
	case rdbdriver.RedshiftTargetResumeCluster:
		_, err = m.ResumeCluster(ctx, t.ClusterID)
	default:
		_, err = m.ResizeCluster(ctx, *t.Resize)
	}

	return err
}
