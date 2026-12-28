package athena

import (
	"context"
	"sort"
	"time"

	"github.com/stackshy/cloudemu/v2/services/athena/driver"
)

// settleQuery is how long an execution takes from submission to its outcome
// when config.Options.AsyncSettle is on. A quarter of it is queue time.
const settleQuery = 3 * time.Second

// queueShare is the fraction of the settle window an execution spends QUEUED.
const queueShare = 4

// executionTimings derives every Statistics timing from the settle window, so
// the numbers agree with the Submission and Completion timestamps
// (Completion = Submission + Total). A zero window (async settling off) gives
// all zeros and Completion == Submission, the synchronous behavior.
func executionTimings(window time.Duration) driver.QueryExecutionStatistics {
	queue := window / queueShare

	return driver.QueryExecutionStatistics{
		QueryQueueTimeInMillis:      queue.Milliseconds(),
		QueryPlanningTimeInMillis:   queue.Milliseconds(),
		EngineExecutionTimeInMillis: (window - queue).Milliseconds(),
		TotalExecutionTimeInMillis:  window.Milliseconds(),
	}
}

func isTerminal(state string) bool {
	switch state {
	case driver.QueryStateQueued, driver.QueryStateRunning:
		return false
	default:
		return true
	}
}

// beginSettle makes a new execution QUEUED. Its statement runs, and its outcome
// is decided, when the window elapses.
func beginSettle(qe *driver.QueryExecution, window time.Duration) {
	qe.Settle = driver.QuerySettle{Window: window}
	qe.Status.State = driver.QueryStateQueued
	qe.Status.StateChangeReason = ""
	qe.Status.CompletionDateTime = time.Time{}
}

// isDue reports whether an execution's window has elapsed by now.
func isDue(qe *driver.QueryExecution, now time.Time) bool {
	return now.Sub(qe.Status.SubmissionDateTime) >= qe.Settle.Window
}

// activeState is the state at now of an execution whose statement has not run.
func activeState(qe *driver.QueryExecution, now time.Time) string {
	if now.Sub(qe.Status.SubmissionDateTime) >= qe.Settle.Window/queueShare {
		return driver.QueryStateRunning
	}

	return qe.Status.State
}

// finish moves an execution whose window has elapsed to its terminal state. It
// runs the statement through run, which may turn the outcome into FAILED.
func finish(qe *driver.QueryExecution, run func(*driver.QueryExecution)) {
	window := qe.Settle.Window

	qe.Status.State = driver.QueryStateSucceeded
	qe.Status.StateChangeReason = ""

	run(qe)

	qe.Status.CompletionDateTime = qe.Status.SubmissionDateTime.Add(window)
	qe.Statistics = executionTimings(window)
}

// cancel moves a still-active execution to its stopped state at now, with timings for
// the time it ran.
func cancel(qe *driver.QueryExecution, now time.Time) {
	elapsed := now.Sub(qe.Status.SubmissionDateTime)
	queue := min(elapsed, qe.Settle.Window/queueShare)

	qe.Status.State = driver.QueryStateCancelled
	qe.Status.StateChangeReason = ""
	qe.Status.CompletionDateTime = now
	qe.Statistics = driver.QueryExecutionStatistics{
		QueryQueueTimeInMillis:      queue.Milliseconds(),
		QueryPlanningTimeInMillis:   queue.Milliseconds(),
		EngineExecutionTimeInMillis: (elapsed - queue).Milliseconds(),
		TotalExecutionTimeInMillis:  elapsed.Milliseconds(),
	}
}

// settleDue advances every active execution as of now, publishes the metrics of
// those that just reached a terminal state and reports whether there were any.
// Their statements run in submission order (a second CREATE DATABASE sees the
// first) and without m.mu: the catalog is another service, which may call back.
// A call that finds another one settling leaves the due executions to it and
// sees them RUNNING until they are done.
func (m *Mock) settleDue(ctx context.Context, now time.Time) bool {
	due := m.claimDue(now)
	if len(due) == 0 {
		return false
	}

	defer m.endSettling()

	run := func(q *driver.QueryExecution) { m.executeStatement(ctx, q) }

	for i := range due {
		finish(&due[i], run)
		m.storeSettled(&due[i])
	}

	m.publishAll(ctx, due)

	return true
}

// claimDue returns the executions whose window has elapsed by now, in
// submission order, and moves the other active ones to the state they are in.
// The caller runs what it gets and then calls endSettling.
func (m *Mock) claimDue(now time.Time) []driver.QueryExecution {
	m.mu.Lock()
	defer m.mu.Unlock()

	var due []driver.QueryExecution

	for _, id := range m.queryExecutions.Keys() {
		qe, ok := m.queryExecutions.Get(id)
		if !ok || isTerminal(qe.Status.State) {
			continue
		}

		qe = copyQueryExecution(qe)
		if isDue(&qe, now) {
			due = append(due, copyQueryExecution(qe))
		}

		if state := activeState(&qe, now); state != qe.Status.State {
			qe.Status.State = state
			m.queryExecutions.Set(id, qe)
		}
	}

	if m.settling || len(due) == 0 {
		return nil
	}

	m.settling = true

	sort.Slice(due, func(i, j int) bool { return due[i].Seq < due[j].Seq })

	return due
}

func (m *Mock) endSettling() {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.settling = false
}

// storeSettled stores a finished execution unless it was deleted meanwhile.
func (m *Mock) storeSettled(qe *driver.QueryExecution) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.queryExecutions.Has(qe.QueryExecutionID) {
		m.queryExecutions.Set(qe.QueryExecutionID, copyQueryExecution(*qe))
	}
}

// observe returns an execution as of now. The second result is false for an
// unknown id.
func (m *Mock) observe(ctx context.Context, id string, now time.Time) (driver.QueryExecution, bool) {
	m.settleDue(ctx, now)

	qe, ok := m.queryExecutions.Get(id)

	return copyQueryExecution(qe), ok
}

func (m *Mock) publishAll(ctx context.Context, done []driver.QueryExecution) {
	for i := range done {
		m.publishTerminalMetrics(ctx, &done[i])
	}
}

// publishTerminalMetrics emits the AWS/Athena metrics of an execution that just
// reached a terminal state, unless its workgroup is gone.
func (m *Mock) publishTerminalMetrics(ctx context.Context, qe *driver.QueryExecution) {
	if wg, ok := m.workGroups.Get(qe.WorkGroup); ok {
		m.emitQueryMetrics(ctx, qe, wg)
	}
}

// StopQueryExecution moves a QUEUED or RUNNING execution to its stopped state. An
// execution that already finished is left as it is, without an error. A stopped
// query never runs its statement.
func (m *Mock) StopQueryExecution(ctx context.Context, id string) error {
	now := m.now()

	m.settleDue(ctx, now)

	stopped, err := m.stopActive(id, now)
	if err != nil {
		return err
	}

	if stopped != nil {
		m.publishTerminalMetrics(ctx, stopped)
	}

	return nil
}

// stopActive cancels a QUEUED or RUNNING execution and returns it, nil when it
// already finished. An execution whose window has elapsed is past stopping,
// even when another call is still running its statement.
func (m *Mock) stopActive(id string, now time.Time) (*driver.QueryExecution, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	qe, ok := m.queryExecutions.Get(id)
	if !ok {
		return nil, notFoundRequest("QueryExecution %s is not found", id)
	}

	if isTerminal(qe.Status.State) || isDue(&qe, now) {
		return nil, nil //nolint:nilnil // nothing to stop is not an error
	}

	qe = copyQueryExecution(qe)
	cancel(&qe, now)
	m.queryExecutions.Set(id, copyQueryExecution(qe))

	return &qe, nil
}

// GetQueryRuntimeStatistics returns the timeline, row counts and output stage of
// an execution. Row counts come from the literal-SELECT result when there is
// one, since there is no engine to scan data. The output stage exists once a
// query has succeeded.
func (m *Mock) GetQueryRuntimeStatistics(ctx context.Context, id string) (*driver.QueryRuntimeStatistics, error) {
	qe, ok := m.observe(ctx, id, m.now())
	if !ok {
		return nil, notFoundRequest("QueryExecution %s is not found", id)
	}

	st := qe.Statistics
	out := &driver.QueryRuntimeStatistics{
		Timeline: driver.QueryRuntimeTimeline{
			QueryQueueTimeInMillis:           st.QueryQueueTimeInMillis,
			QueryPlanningTimeInMillis:        st.QueryPlanningTimeInMillis,
			EngineExecutionTimeInMillis:      st.EngineExecutionTimeInMillis,
			ServicePreProcessingTimeInMillis: st.ServicePreProcessingTimeInMillis,
			ServiceProcessingTimeInMillis:    st.ServiceProcessingTimeInMillis,
			TotalExecutionTimeInMillis:       st.TotalExecutionTimeInMillis,
		},
		Rows: driver.QueryRuntimeRows{InputBytes: st.DataScannedInBytes},
	}

	if qe.Status.State != driver.QueryStateSucceeded {
		return out, nil
	}

	if res, ok := literalSelectResults(qe.Query); ok && len(res.Rows) > 0 {
		out.Rows.OutputRows = int64(len(res.Rows) - 1)
	}

	out.OutputStage = &driver.QueryStage{
		StageID:       1,
		State:         driver.QueryStateSucceeded,
		ExecutionTime: st.EngineExecutionTimeInMillis,
		InputBytes:    out.Rows.InputBytes,
		OutputRows:    out.Rows.OutputRows,
	}

	return out, nil
}

// Tick settles every active execution and FEDERATED catalog against now, so
// terminal states and their metrics appear without a client polling. It has the
// config.Tickable signature and reports whether anything changed.
func (m *Mock) Tick(ctx context.Context, now time.Time) bool {
	changed := m.settleDue(ctx, now)

	if m.settleCatalogs(now) {
		changed = true
	}

	return changed
}
