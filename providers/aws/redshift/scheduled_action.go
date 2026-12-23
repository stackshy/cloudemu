package redshift

import (
	"context"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Target action types of a scheduled action.
const (
	TargetPauseCluster  = "PauseCluster"
	TargetResumeCluster = "ResumeCluster"
	TargetResizeCluster = "ResizeCluster"
)

// Scheduled action filter names.
const (
	filterClusterIdentifier = "cluster-identifier"
	filterIAMRole           = "iam-role"
)

// maxNextInvocations is how many upcoming runs a read lists. AWS does not
// document its own number.
const maxNextInvocations = 5

// TargetAction is the operation a scheduled action runs.
type TargetAction struct {
	// Type is one of the Target constants.
	Type      string
	ClusterID string
	// Resize holds the resize settings of a ResizeCluster action.
	Resize *ResizeClusterInput `json:",omitempty"`
}

// ScheduledAction pauses, resumes or resizes a cluster on a schedule.
type ScheduledAction struct {
	Name        string
	Schedule    string
	IAMRole     string
	Description string
	StartTime   time.Time
	EndTime     time.Time
	Enabled     bool
	Target      TargetAction
	// HandledUntil is the time up to which runs have been dealt with.
	HandledUntil time.Time
	// NextInvocations is worked out on read. Empty for a disabled action.
	NextInvocations []time.Time `json:"-"`
}

// ScheduledActionInput holds the fields to set. On modify, a nil field is left
// as it is.
type ScheduledActionInput struct {
	Schedule    *string
	IAMRole     *string
	Description *string
	StartTime   *time.Time
	EndTime     *time.Time
	Enable      *bool
	Target      *TargetAction
}

// ScheduledActionFilter narrows DescribeScheduledActions. Zero fields match
// everything.
type ScheduledActionFilter struct {
	Name       string
	TargetType string
	Active     *bool
	// StartTime and EndTime keep only active actions that run between them.
	StartTime time.Time
	EndTime   time.Time
	// Filters maps cluster-identifier or iam-role to the accepted values.
	Filters map[string][]string
}

func errScheduledActionNotFound(name string) error {
	return newFault(cerrors.NotFound, "ScheduledActionNotFound", "scheduled action %q not found", name)
}

// CreateScheduledAction creates a scheduled action. It is enabled unless Enable
// is false.
func (m *Mock) CreateScheduledAction(ctx context.Context, name string, in ScheduledActionInput) (*ScheduledAction, error) {
	defer m.flushEvents(ctx)

	if name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "ScheduledActionName is required")
	}

	action := ScheduledAction{Name: name, Enabled: true, HandledUntil: m.opts.Clock.Now().UTC()}
	applyScheduledAction(&action, &in)

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.scheduledActions.Has(name) {
		return nil, newFault(cerrors.AlreadyExists, "ScheduledActionAlreadyExists", "scheduled action %q already exists", name)
	}

	return m.storeScheduledActionLocked(&action, evScheduledCreated)
}

// ModifyScheduledAction changes the given fields of a scheduled action.
func (m *Mock) ModifyScheduledAction(ctx context.Context, name string, in ScheduledActionInput) (*ScheduledAction, error) {
	defer m.flushEvents(ctx)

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
func (m *Mock) storeScheduledActionLocked(action *ScheduledAction, event string) (*ScheduledAction, error) {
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
func (m *Mock) DescribeScheduledActions(_ context.Context, f ScheduledActionFilter) ([]ScheduledAction, error) {
	if err := validateScheduledActionFilter(&f); err != nil {
		return nil, err
	}

	if f.Name != "" && !m.scheduledActions.Has(f.Name) {
		return nil, errScheduledActionNotFound(f.Name)
	}

	now := m.opts.Clock.Now()
	out := []ScheduledAction{}

	for _, a := range m.scheduledActions.SortedValues() { //nolint:gocritic // rows are copied into the result anyway.
		if f.matches(&a, now) {
			out = append(out, readScheduledAction(a, now))
		}
	}

	return out, nil
}

func validateScheduledActionFilter(f *ScheduledActionFilter) error {
	switch f.TargetType {
	case "", TargetPauseCluster, TargetResumeCluster, TargetResizeCluster:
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

func (f *ScheduledActionFilter) matches(a *ScheduledAction, now time.Time) bool {
	if (f.Name != "" && f.Name != a.Name) || (f.TargetType != "" && f.TargetType != a.Target.Type) ||
		(f.Active != nil && *f.Active != a.Enabled) {
		return false
	}

	return matchesAny(f.Filters[filterClusterIdentifier], a.Target.ClusterID) &&
		matchesAny(f.Filters[filterIAMRole], a.IAMRole) && f.runsInWindow(a, now)
}

// runsInWindow reports whether an active action runs between the filter's start
// and end times. With neither set every action matches.
func (f *ScheduledActionFilter) runsInWindow(a *ScheduledAction, now time.Time) bool {
	if f.StartTime.IsZero() && f.EndTime.IsZero() {
		return true
	}

	from := f.StartTime
	if from.IsZero() {
		from = now
	}

	runs := a.invocations(from, 1)

	return a.Enabled && len(runs) > 0 && (f.EndTime.IsZero() || runs[0].Before(f.EndTime))
}

func applyScheduledAction(a *ScheduledAction, in *ScheduledActionInput) {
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

	if in.Target != nil {
		a.Target = cloneTarget(*in.Target)
		if a.Target.Resize != nil {
			a.Target.Resize.ClusterID = a.Target.ClusterID
		}
	}
}

func (m *Mock) validateScheduledActionLocked(a *ScheduledAction) error {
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

func validateTarget(t *TargetAction) error {
	switch t.Type {
	case TargetPauseCluster, TargetResumeCluster:
		return nil
	case TargetResizeCluster:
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
func (a *ScheduledAction) invocations(after time.Time, limit int) []time.Time {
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
func (a *ScheduledAction) latestDue(now time.Time) (time.Time, bool) {
	var (
		latest time.Time
		found  bool
	)

	for after := a.HandledUntil; ; after = latest {
		runs := a.invocations(after, 1)
		if len(runs) == 0 || runs[0].After(now) {
			return latest, found
		}

		latest, found = runs[0], true
	}
}

//nolint:gocritic // takes a value on purpose: it returns an independent copy.
func readScheduledAction(a ScheduledAction, now time.Time) ScheduledAction {
	a.Target = cloneTarget(a.Target)
	a.NextInvocations = nil

	if a.Enabled {
		a.NextInvocations = a.invocations(now, maxNextInvocations)
	}

	return a
}

func cloneTarget(t TargetAction) TargetAction {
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
	target TargetAction
}

// Tick runs the scheduled actions that are due and publishes event
// notifications that were waiting for their time. An action that missed several
// runs since the last tick runs once, and actions run in the order they were
// due. It has the config.Tickable signature and is called by the serve
// scheduler; library callers can call it with a FakeClock time.
func (m *Mock) Tick(now time.Time) bool {
	ctx := context.Background()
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

		at, ok := a.latestDue(now)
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

func (m *Mock) runTarget(ctx context.Context, t *TargetAction) error {
	var err error

	switch t.Type {
	case TargetPauseCluster:
		_, err = m.PauseCluster(ctx, t.ClusterID)
	case TargetResumeCluster:
		_, err = m.ResumeCluster(ctx, t.ClusterID)
	default:
		_, err = m.ResizeCluster(ctx, *t.Resize)
	}

	return err
}
