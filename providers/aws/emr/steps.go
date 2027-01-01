package emr

import (
	"context"
	"slices"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// cancelSubmitted / cancelFailed are the CancelStepsInfo request-status values.
const (
	cancelSubmitted = "SUBMITTED"
	cancelFailed    = "FAILED"
)

const (
	// maxActiveSteps is how many PENDING and RUNNING steps a cluster may have, and
	// so also how many RunJobFlow accepts.
	maxActiveSteps = 256
	// maxCancelSteps is how many step ids one CancelSteps call accepts.
	maxCancelSteps = 256
	// maxListStepIDs is how many step ids ListSteps accepts as a filter.
	maxListStepIDs = 10
)

var _ driver.StepCanceler = (*Mock)(nil)

// newStep builds a PENDING step and records its event.
func (s *Mock) newStep(ctx context.Context, c *driver.Cluster, sc *driver.StepConfig, now time.Time) *driver.Step {
	st := &driver.Step{
		ID:               s.newID("s-"),
		Name:             deref(sc.Name),
		ActionOnFailure:  sc.ActionOnFailure,
		State:            stepPending,
		Submitted:        now,
		ExecutionRoleArn: sc.ExecutionRoleArn,
	}

	if h := sc.HadoopJarStep; h != nil {
		st.Jar = deref(h.Jar)
		st.MainClass = deref(h.MainClass)
		st.Args = slices.Clone(h.Args)

		for _, p := range h.Properties {
			st.Properties = append(st.Properties, driver.KeyValue{Key: deref(p.Key), Value: deref(p.Value)})
		}
	}

	s.enqueueStepEvent(ctx, c, st, now)

	return st
}

// AddJobFlowSteps appends steps to a live cluster and returns their ids.
func (s *Mock) AddJobFlowSteps(ctx context.Context, clusterID string, steps []driver.StepConfig) ([]string, error) {
	ctx, now, done := s.begin(ctx)
	defer done()

	c, err := s.liveCluster(clusterID)
	if err != nil {
		return nil, err
	}

	if err := validateNewSteps(c, steps); err != nil {
		return nil, err
	}

	ids := make([]string, 0, len(steps))

	for i := range steps {
		st := s.newStep(ctx, c, &steps[i], now)
		c.Steps = append(c.Steps, st)
		ids = append(ids, st.ID)
	}

	s.schedule(ctx, c, now)
	s.advance(ctx, c, now)
	s.saveCluster(c)

	return ids, nil
}

const actionContinue = "CONTINUE"

// validateNewSteps checks steps about to be added to c.
func validateNewSteps(c *driver.Cluster, steps []driver.StepConfig) error {
	active := 0

	for _, st := range c.Steps {
		if st.State == stepPending || st.State == stepRunning {
			active++
		}
	}

	return validateSteps(steps, active, c.StepConcurrency)
}

// validateSteps checks new steps for a cluster that already has active steps
// pending or running.
func validateSteps(steps []driver.StepConfig, active int, concurrency int32) error {
	if active+len(steps) > maxActiveSteps {
		return validationErrorf("Maximum number of active steps (State = 'Running' or 'Pending') for cluster exceeded: %d.",
			maxActiveSteps)
	}

	for i := range steps {
		a := steps[i].ActionOnFailure

		if err := validateEnum("steps.actionOnFailure", a,
			"TERMINATE_JOB_FLOW", "TERMINATE_CLUSTER", "CANCEL_AND_WAIT", actionContinue); err != nil {
			return err
		}

		if concurrency > 1 && a != "" && a != actionContinue {
			return validationErrorf("ActionOnFailure %s is not valid when StepConcurrencyLevel is greater than 1.", a)
		}
	}

	return nil
}

// CancelSteps requests cancellation of the named steps on a cluster. A PENDING
// step is canceled at once and a RUNNING one goes through CANCEL_PENDING; both
// report SUBMITTED. A step already in a terminal state reports FAILED.
func (s *Mock) CancelSteps(ctx context.Context, clusterID string, stepIDs []string) ([]driver.CancelStepsInfo, error) {
	return s.CancelStepsWithOption(ctx, clusterID, stepIDs, "")
}

// CancelStepsWithOption is CancelSteps with a StepCancellationOption. Both
// options end the same way: a step here has no process to interrupt or kill.
//
//cloudemu:name CancelSteps
func (s *Mock) CancelStepsWithOption(
	ctx context.Context, clusterID string, stepIDs []string, option string,
) ([]driver.CancelStepsInfo, error) {
	if err := validateEnum("stepCancellationOption", option, "SEND_INTERRUPT", "TERMINATE_PROCESS"); err != nil {
		return nil, err
	}

	if len(stepIDs) == 0 {
		return nil, nullMember("stepIds")
	}

	if len(stepIDs) > maxCancelSteps {
		return nil, validationErrorf("CancelSteps accepts at most %d step ids, got %d.", maxCancelSteps, len(stepIDs))
	}

	ctx, now, done := s.begin(ctx)
	defer done()

	c, ok := s.clusterCopy(clusterID)
	if !ok {
		return nil, notFound(clusterID)
	}

	if !supportsCancelSteps(c.ReleaseLabel) {
		return nil, cerrors.Newf(cerrors.FailedPrecondition,
			"CancelSteps is not supported on release %s.", c.ReleaseLabel)
	}

	out := make([]driver.CancelStepsInfo, 0, len(stepIDs))
	for _, id := range stepIDs {
		out = append(out, s.cancelStep(ctx, c, id, now))
	}

	s.advance(ctx, c, now)
	s.saveCluster(c)

	return out, nil
}

// cancelStep applies a cancellation request to one step and returns its outcome.
func (s *Mock) cancelStep(ctx context.Context, c *driver.Cluster, id string, now time.Time) driver.CancelStepsInfo {
	fail := func(reason string) driver.CancelStepsInfo {
		return driver.CancelStepsInfo{StepID: id, Status: cancelFailed, Reason: reason}
	}

	st := findStep(c, id)
	if st == nil {
		return fail("Step does not exist.")
	}

	switch st.State {
	case stepPending:
		s.endStep(ctx, c, st, stepCancelled, now)
	case stepRunning:
		if !supportsCancelRunning(c.ReleaseLabel) {
			return fail("Step is running. Running steps can be canceled on release emr-5.28.0 and later.")
		}

		due := now.Add(c.PhaseDuration)
		st.State = stepCancelPending
		st.DueAt = &due
		s.enqueueStepEvent(ctx, c, st, now)
	default:
		return fail("Step is in " + st.State + " state and cannot be canceled.")
	}

	return driver.CancelStepsInfo{StepID: id, Status: cancelSubmitted}
}

// ListSteps returns the steps of a cluster newest-first, filtered by state and
// by at most 10 ids.
func (s *Mock) ListSteps(ctx context.Context, clusterID string, f driver.StepFilter) ([]*driver.Step, error) {
	if len(f.IDs) > maxListStepIDs {
		return nil, validationErrorf("ListSteps accepts at most %d step ids.", maxListStepIDs)
	}

	_, _, done := s.begin(ctx)
	defer done()

	c, ok := s.clusters.Get(clusterID)
	if !ok {
		return nil, notFound(clusterID)
	}

	out := make([]*driver.Step, 0, len(c.Steps))

	for i := len(c.Steps) - 1; i >= 0; i-- {
		st := c.Steps[i]
		if matchesStep(f, st) {
			out = append(out, copyStep(st))
		}
	}

	return out, nil
}

// DescribeStep returns a copy of a single step on a cluster.
func (s *Mock) DescribeStep(ctx context.Context, clusterID, stepID string) (*driver.Step, error) {
	_, _, done := s.begin(ctx)
	defer done()

	c, ok := s.clusters.Get(clusterID)
	if !ok {
		return nil, notFound(clusterID)
	}

	st := findStep(c, stepID)
	if st == nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "Step id '%s' is not valid.", stepID)
	}

	return copyStep(st), nil
}

func findStep(c *driver.Cluster, id string) *driver.Step {
	for _, st := range c.Steps {
		if st.ID == id {
			return st
		}
	}

	return nil
}
