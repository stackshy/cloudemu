package athena

import (
	"context"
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

// beginSettle turns a freshly executed statement into a QUEUED one that reaches
// its outcome after window.
func beginSettle(qe *driver.QueryExecution, window time.Duration) {
	qe.Settle = driver.QuerySettle{
		Window:        window,
		Outcome:       qe.Status.State,
		OutcomeReason: qe.Status.StateChangeReason,
	}
	qe.Status.State = driver.QueryStateQueued
	qe.Status.StateChangeReason = ""
	qe.Status.CompletionDateTime = time.Time{}
}

// advance moves an execution along the clock and reports whether it just
// reached a terminal state. The caller holds m.mu and stores the result.
func advance(qe *driver.QueryExecution, now time.Time) bool {
	if isTerminal(qe.Status.State) {
		return false
	}

	window := qe.Settle.Window
	elapsed := now.Sub(qe.Status.SubmissionDateTime)

	switch {
	case elapsed >= window:
		qe.Status.State = qe.Settle.Outcome
		qe.Status.StateChangeReason = qe.Settle.OutcomeReason
		qe.Status.CompletionDateTime = qe.Status.SubmissionDateTime.Add(window)
		qe.Statistics = executionTimings(window)
		qe.Settle.MetricsEmitted = true

		return true
	case elapsed >= window/queueShare:
		qe.Status.State = driver.QueryStateRunning
	}

	return false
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
	qe.Settle.MetricsEmitted = true
}

// observe returns an execution as of now. It advances the execution under m.mu,
// stores the new state, and publishes the terminal-state metrics once, after the
// lock is released. The second result is false for an unknown id.
func (m *Mock) observe(ctx context.Context, id string, now time.Time) (driver.QueryExecution, bool) {
	m.mu.Lock()

	qe, ok := m.queryExecutions.Get(id)
	if !ok {
		m.mu.Unlock()

		return driver.QueryExecution{}, false
	}

	qe = copyQueryExecution(qe)
	done := advance(&qe, now)

	m.queryExecutions.Set(id, copyQueryExecution(qe))
	m.mu.Unlock()

	if done {
		m.publishTerminalMetrics(ctx, &qe)
	}

	return qe, true
}

// publishTerminalMetrics emits the AWS/Athena metrics of an execution that just
// reached a terminal state, unless its workgroup is gone.
func (m *Mock) publishTerminalMetrics(ctx context.Context, qe *driver.QueryExecution) {
	if wg, ok := m.workGroups.Get(qe.WorkGroup); ok {
		m.emitQueryMetrics(ctx, qe, wg)
	}
}

// StopQueryExecution moves a QUEUED or RUNNING execution to its stopped state. An
// execution that already finished is left as it is, without an error.
func (m *Mock) StopQueryExecution(ctx context.Context, id string) error {
	now := m.now()

	m.mu.Lock()

	qe, ok := m.queryExecutions.Get(id)
	if !ok {
		m.mu.Unlock()

		return notFoundRequest("QueryExecution %s is not found", id)
	}

	qe = copyQueryExecution(qe)
	settled := advance(&qe, now)
	stopped := false

	if !settled && !isTerminal(qe.Status.State) {
		cancel(&qe, now)

		stopped = true
	}

	m.queryExecutions.Set(id, copyQueryExecution(qe))
	m.mu.Unlock()

	if settled || stopped {
		m.publishTerminalMetrics(ctx, &qe)
	}

	return nil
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
func (m *Mock) Tick(now time.Time) bool {
	ctx := context.Background()
	changed := false

	for _, id := range m.queryExecutions.Keys() {
		qe, ok := m.queryExecutions.Get(id)
		if !ok || isTerminal(qe.Status.State) {
			continue
		}

		before := qe.Status.State

		if got, ok := m.observe(ctx, id, now); ok && got.Status.State != before {
			changed = true
		}
	}

	if m.settleCatalogs(now) {
		changed = true
	}

	return changed
}
