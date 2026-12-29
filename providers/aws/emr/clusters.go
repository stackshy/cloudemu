package emr

import (
	"context"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// A cluster moves STARTING -> BOOTSTRAPPING -> RUNNING while it has steps and
// WAITING while it has none, then TERMINATING -> TERMINATED. Steps run in the
// order they were submitted, StepConcurrency at a time.
//
// The moves are driven by the clock, not by goroutines: every transition has a
// due time on the record (Cluster.DueAt, Step.DueAt) and advance applies the
// ones that have come due, in order, at the start of each API call and on Tick.
// By default every duration is zero, so a new cluster is ready and its steps
// have completed before RunJobFlow returns. With asynchronous settling the
// durations are real and a client can observe, wait for and cancel the work.
//
// A transient cluster does not end the instant its last step does, in either
// mode. Clients wait for a new cluster to be RUNNING before anything else, and
// treat a terminated one as a failed launch, so it stays RUNNING until
// DescribeCluster has reported that state and runningLinger has passed, or for
// unseenRunningHold when nobody describes it. See holdRunning and observe.

const (
	// runningLinger is how long a finished transient cluster stays RUNNING after
	// DescribeCluster first reported it so. Terraform describes a new cluster
	// again right after its waiter succeeds and fails if it is gone by then. It is
	// shorter than the 30 seconds between two polls of the SDK waiters, so waiting
	// for the cluster to terminate takes one more poll.
	runningLinger = 10 * time.Second

	// unseenRunningHold is how long it stays RUNNING when nobody describes it. It
	// is longer than the 30 seconds Terraform waits before its first poll.
	unseenRunningHold = time.Minute
)

// StateChangeReason codes and messages.
const (
	reasonUserRequest = "USER_REQUEST"
	reasonStepsDone   = "ALL_STEPS_COMPLETED"

	messageUserRequest = "Terminated by user request"
	messageStepsDone   = "Steps completed"
	messageReady       = "Cluster ready to run steps."
	messageStepDone    = "Waiting after step completed"
)

// begin opens a provider operation: it takes the mutex, applies the lifecycle
// transitions that have come due and returns the operation's time. The operation
// passes the returned context on, which collects the events it produces. done
// releases the mutex before they are published, because an event target may call
// back into this service.
func (s *Mock) begin(ctx context.Context) (scoped context.Context, now time.Time, done func()) {
	scoped, flush := lifecycle.Boundary(ctx)

	s.mu.Lock()

	now = s.clock.Now().UTC()
	s.advanceAll(scoped, now)

	return scoped, now, func() {
		s.mu.Unlock()
		flush()
	}
}

// advanceAll applies every due transition and reports whether any state changed.
func (s *Mock) advanceAll(ctx context.Context, now time.Time) bool {
	changed := false

	for _, id := range s.order {
		c, ok := s.clusters.Get(id)
		if !ok || c == nil || (c.DueAt == nil && c.PhaseDuration == 0 && c.StepDuration == 0) {
			continue
		}

		if due := nextDue(c); due == nil || due.After(now) {
			continue
		}

		c = copyCluster(c)
		s.advance(ctx, c, now)
		s.saveCluster(c)

		changed = true
	}

	return s.advanceNotebooks(now) || changed
}

// advance applies the transitions of c that are due by now, oldest first.
func (s *Mock) advance(ctx context.Context, c *driver.Cluster, now time.Time) {
	for {
		due := nextDue(c)
		if due == nil || due.After(now) {
			return
		}

		at := *due

		if c.DueAt != nil && !c.DueAt.After(at) {
			s.nextPhase(ctx, c, at)
		} else {
			s.finishSteps(ctx, c, at)
		}

		s.schedule(ctx, c, at)
	}
}

// nextDue returns the earliest transition time of a cluster, nil when it has
// none.
func nextDue(c *driver.Cluster) *time.Time {
	due := c.DueAt

	for _, st := range c.Steps {
		if st.DueAt != nil && (due == nil || st.DueAt.Before(*due)) {
			due = st.DueAt
		}
	}

	return due
}

// nextPhase moves a cluster out of the timed state it is in.
func (s *Mock) nextPhase(ctx context.Context, c *driver.Cluster, at time.Time) {
	c.DueAt = nil

	switch c.State {
	case stateStarting:
		due := at.Add(c.PhaseDuration)
		c.State = stateBootstrapping
		c.DueAt = &due
		setNodeState(c, nodeBootstrapping, at)
	case stateBootstrapping:
		c.Ready = at
		setNodeState(c, nodeRunning, at)
		s.settleIdle(ctx, c, at)
	case stateRunning:
		s.terminate(ctx, c, reasonStepsDone, messageStepsDone, at)
	case stateTerminating:
		c.State = stateTerminated
		c.End = &at
		setNodeState(c, nodeTerminated, at)
		s.enqueueClusterEvent(ctx, c, at)
	}
}

// settleIdle gives a cluster that just came up its first state: WAITING, unless
// it has steps to run or is transient, which make it RUNNING.
//
// The default zero-duration mode keeps a transient cluster without steps in
// WAITING, where real EMR would end it. Callers that never set
// KeepJobFlowAliveWhenNoSteps rely on using the cluster right after creation.
func (s *Mock) settleIdle(ctx context.Context, c *driver.Cluster, at time.Time) {
	pending, active := countSteps(c)
	if pending+active > 0 || (!c.KeepAlive && c.PhaseDuration > 0) {
		s.toRunning(ctx, c, at)

		return
	}

	c.State = stateWaiting
	c.StateChangeCode, c.StateChangeMessage = "", messageReady
	s.enqueueClusterEvent(ctx, c, at)
}

func (s *Mock) toRunning(ctx context.Context, c *driver.Cluster, at time.Time) {
	c.State = stateRunning
	c.StateChangeCode, c.StateChangeMessage = "", ""
	c.RunningSeen = nil
	s.enqueueClusterEvent(ctx, c, at)
}

// schedule starts pending steps while the cluster has free step slots, and
// takes a RUNNING cluster whose steps have all ended to WAITING, or towards
// termination when it is transient. Termination protection does not stop that.
func (s *Mock) schedule(ctx context.Context, c *driver.Cluster, at time.Time) {
	if c.State != stateRunning && c.State != stateWaiting {
		return
	}

	pending, active := countSteps(c)

	if pending > 0 && c.State == stateWaiting {
		s.toRunning(ctx, c, at)
	}

	active += s.startSteps(ctx, c, max(1, int(c.StepConcurrency))-active, at)

	if c.State != stateRunning {
		return
	}

	if active > 0 {
		c.DueAt = nil // new steps arrived while the cluster was about to end

		return
	}

	if !c.KeepAlive {
		holdRunning(c, at)

		return
	}

	c.DueAt = nil
	c.State = stateWaiting
	c.StateChangeCode, c.StateChangeMessage = "", messageStepDone
	s.enqueueClusterEvent(ctx, c, at)
}

// holdRunning schedules the end of a transient cluster whose steps are done. A
// cluster already waiting for its end keeps the time it has.
func holdRunning(c *driver.Cluster, at time.Time) {
	if c.DueAt != nil {
		return
	}

	due := at.Add(unseenRunningHold)

	if c.RunningSeen != nil {
		due = c.RunningSeen.Add(runningLinger)
		if due.Before(at) {
			due = at
		}
	}

	c.DueAt = &due
}

// observe records that a caller is being told cluster c is RUNNING. The first
// time brings the end of a finished transient cluster to runningLinger from now.
// The caller holds the provider mutex for writing, as begin takes it.
func (s *Mock) observe(c *driver.Cluster, now time.Time) {
	if c.State != stateRunning || c.RunningSeen != nil {
		return
	}

	c = copyCluster(c)
	c.RunningSeen = &now

	if c.DueAt != nil {
		due := now.Add(runningLinger)
		c.DueAt = &due
	}

	s.saveCluster(c)
}

// startSteps starts up to slots pending steps, oldest first, and returns how
// many it started.
func (s *Mock) startSteps(ctx context.Context, c *driver.Cluster, slots int, at time.Time) int {
	started := 0

	for _, st := range c.Steps {
		if started >= slots {
			break
		}

		if st.State != stepPending {
			continue
		}

		due := at.Add(c.StepDuration)
		st.State = stepRunning
		st.Started = &at
		st.DueAt = &due
		started++

		s.enqueueStepEvent(ctx, c, st, at)
	}

	return started
}

// countSteps returns how many steps wait for a slot and how many hold one.
func countSteps(c *driver.Cluster) (pending, active int) {
	for _, st := range c.Steps {
		switch st.State {
		case stepPending:
			pending++
		case stepRunning, stepCancelPending:
			active++
		}
	}

	return pending, active
}

// finishSteps ends every step due at at: a running one completes and a
// cancel-pending one is canceled.
func (s *Mock) finishSteps(ctx context.Context, c *driver.Cluster, at time.Time) {
	for _, st := range c.Steps {
		if st.DueAt == nil || st.DueAt.After(at) {
			continue
		}

		final := stepCompleted
		if st.State == stepCancelPending {
			final = stepCancelled
		}

		s.endStep(ctx, c, st, final, at)
	}
}

func (s *Mock) endStep(ctx context.Context, c *driver.Cluster, st *driver.Step, state string, at time.Time) {
	st.State = state
	st.Ended = &at
	st.DueAt = nil
	s.enqueueStepEvent(ctx, c, st, at)
}

// terminate starts shutting a cluster down. Steps that have not finished are
// canceled.
func (s *Mock) terminate(ctx context.Context, c *driver.Cluster, code, message string, at time.Time) {
	for _, st := range c.Steps {
		switch st.State {
		case stepPending, stepRunning, stepCancelPending:
			s.endStep(ctx, c, st, stepCancelled, at)
		}
	}

	due := at.Add(c.PhaseDuration)
	c.State = stateTerminating
	c.StateChangeCode = code
	c.StateChangeMessage = message
	c.DueAt = &due
	setNodeState(c, nodeTerminating, at)
}

// TerminateJobFlows shuts down each named live cluster. Unknown or
// already-terminated ids are ignored, matching TerminateJobFlows' idempotency.
func (s *Mock) TerminateJobFlows(ctx context.Context, ids []string) error {
	ctx, now, done := s.begin(ctx)
	defer done()

	// Real EMR refuses the whole call when any live target is protected, so
	// nothing is terminated in that case.
	for _, id := range ids {
		if c, ok := s.clusters.Get(id); ok && !isTerminal(c.State) && c.TerminationProtected {
			return validationErrorf("Could not shut down one or more job flows since they are termination protected.")
		}
	}

	for _, id := range ids {
		c, ok := s.clusterCopy(id)
		if !ok || isTerminal(c.State) {
			continue
		}

		s.terminate(ctx, c, reasonUserRequest, messageUserRequest, now)
		s.advance(ctx, c, now)
		s.saveCluster(c)
	}

	return nil
}

// liveCluster returns a copy of a cluster that has not been terminated. The
// caller holds the provider mutex.
func (s *Mock) liveCluster(id string) (*driver.Cluster, error) {
	c, ok := s.clusterCopy(id)
	if !ok {
		return nil, notFound(id)
	}

	if isTerminal(c.State) {
		return nil, cerrors.Newf(cerrors.FailedPrecondition, "Cluster '%s' is terminated.", id)
	}

	return c, nil
}

// nodeStateOf returns the state of nodes added to a cluster in the given state.
func nodeStateOf(clusterState string) string {
	switch clusterState {
	case stateStarting:
		return nodeProvisioning
	case stateBootstrapping:
		return nodeBootstrapping
	default:
		return nodeRunning
	}
}

// The reason of a group, fleet or instance that ended with its cluster.
const (
	nodeEndedCode    = "CLUSTER_TERMINATED"
	nodeEndedMessage = "Job flow terminated"
)

// nodeReason returns the state change reason of a node, empty while it is up.
func nodeReason(state string) (code, message string) {
	if state == nodeTerminated {
		return nodeEndedCode, nodeEndedMessage
	}

	return "", ""
}

// setNodeState moves every group, fleet and instance of a cluster to state.
func setNodeState(c *driver.Cluster, state string, at time.Time) {
	for _, g := range c.InstanceGroups {
		g.State = state
		g.Ready, g.End = nodeTimes(state, g.Ready, g.End, at)
		g.StateChangeCode, g.StateChangeMessage = nodeReason(state)
		setInstanceState(g.Instances, state, at)
		g.Running = runningNodes(g.Instances)
	}

	for _, f := range c.InstanceFleets {
		f.State = state
		f.Ready, f.End = nodeTimes(state, f.Ready, f.End, at)
		f.StateChangeCode, f.StateChangeMessage = nodeReason(state)
		setInstanceState(f.Instances, state, at)
		sumFleetCapacity(f)
	}
}

func setInstanceState(instances []*driver.Instance, state string, at time.Time) {
	// An instance has no TERMINATING state: it runs until it is gone.
	if state == nodeTerminating {
		return
	}

	for _, inst := range instances {
		inst.State = state
		inst.Ready, inst.End = nodeTimes(state, inst.Ready, inst.End, at)
		inst.StateChangeCode, inst.StateChangeMessage = nodeReason(state)
	}
}

func nodeTimes(state string, ready, end *time.Time, at time.Time) (newReady, newEnd *time.Time) {
	switch state {
	case nodeRunning:
		return &at, end
	case nodeTerminated:
		return ready, &at
	default:
		return ready, end
	}
}

func runningNodes(instances []*driver.Instance) int32 {
	var n int32

	for _, inst := range instances {
		if inst.State == nodeRunning {
			n++
		}
	}

	return n
}

// ModifyCluster changes a live cluster's step concurrency or extended-support
// setting. A higher concurrency starts waiting steps at once.
func (s *Mock) ModifyCluster(ctx context.Context, clusterID string, in driver.ModifyClusterInput) (*driver.Cluster, error) {
	if err := validateStepConcurrency(in.StepConcurrencyLevel); err != nil {
		return nil, err
	}

	ctx, now, done := s.begin(ctx)
	defer done()

	c, err := s.liveCluster(clusterID)
	if err != nil {
		return nil, err
	}

	if in.StepConcurrencyLevel != nil {
		c.StepConcurrency = *in.StepConcurrencyLevel
	}

	if in.ExtendedSupport != nil {
		c.ExtendedSupport = copyPointer(in.ExtendedSupport)
	}

	s.schedule(ctx, c, now)
	s.advance(ctx, c, now)
	s.saveCluster(c)

	return viewCluster(c, now), nil
}
