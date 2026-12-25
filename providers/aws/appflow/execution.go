package appflow

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/appflow/driver"
)

// maxCancelIDs is the most run ids one CancelFlowExecutions call accepts.
const maxCancelIDs = 100

// executionRecord is a stored run. The embedded execution holds its final state,
// reached at LastUpdatedAt; until then reads report the interim status.
type executionRecord struct {
	driver.FlowExecution
	Interim   string    `json:",omitempty"`
	InterimAt time.Time `json:",omitzero"`
	// ReportPending is set while the end of the run has not been published yet.
	ReportPending bool `json:",omitempty"`
}

// settled reports whether the run has reached its final state by now.
func (r *executionRecord) settled(now time.Time) bool {
	return r.Interim == "" || !now.Before(r.LastUpdatedAt)
}

// observe returns the run as a caller sees it at now.
func (r *executionRecord) observe(now time.Time) driver.FlowExecution {
	out := r.FlowExecution
	if !r.settled(now) {
		out.ExecutionStatus = r.Interim
		out.LastUpdatedAt = r.InterimAt
	}

	return out
}

// recordRun appends a new run to the flow's history. It completes at once, or
// after a short InProgress window under async settling. The caller holds runMu.
func (m *Mock) recordRun(flowName string) executionRecord {
	now := m.now()
	d := m.opts.SettleDuration(settle.DefaultFlowRunSettle)

	run := executionRecord{FlowExecution: driver.FlowExecution{
		ExecutionID:     idgen.UUID(),
		ExecutionStatus: driver.ExecutionStatusSuccessful,
		StartedAt:       now,
		LastUpdatedAt:   now.Add(d),
	}}

	if d > 0 {
		run.Interim, run.InterimAt, run.ReportPending = driver.ExecutionStatusInProgress, now, true
	}

	hist, _ := m.executions.Get(flowName)
	m.executions.Set(flowName, append(slices.Clone(hist), run))

	return run
}

// hasActiveRun reports whether a run of the flow is still going at now.
func (m *Mock) hasActiveRun(flowName string, now time.Time) bool {
	hist, _ := m.executions.Get(flowName)

	return slices.ContainsFunc(hist, func(r executionRecord) bool { return !r.settled(now) })
}

// lastRun summarizes the flow's most recent run, or nil when it never ran.
func (m *Mock) lastRun(flowName string) *driver.ExecutionDetails {
	hist, _ := m.executions.Get(flowName)
	if len(hist) == 0 {
		return nil
	}

	run := hist[len(hist)-1].observe(m.now())

	return &driver.ExecutionDetails{Status: run.ExecutionStatus, Time: run.StartedAt}
}

// DescribeFlowExecutionRecords lists a flow's runs, newest first.
func (m *Mock) DescribeFlowExecutionRecords(ctx context.Context, flowName string,
	page driver.Page) ([]driver.FlowExecution, string, error) {
	now := m.now()
	m.reportFinishedRuns(ctx, now)

	if !m.flows.Has(flowName) {
		return nil, "", notFound("flow %s not found", flowName)
	}

	hist, _ := m.executions.Get(flowName)

	all := make([]driver.FlowExecution, len(hist))
	for i := range hist {
		all[len(hist)-1-i] = hist[i].observe(now)
	}

	start, end, next := paginate(len(all), page)

	return all[start:end], next, nil
}

// CancelFlowExecutions cancels the flow's in-progress runs, or only the ones
// named. A canceled run reports CancelStarted, then Canceled. The ids that name no
// in-progress run of the flow are returned.
func (m *Mock) CancelFlowExecutions(ctx context.Context, flowName string, executionIDs []string) ([]string, error) {
	if flowName == "" {
		return nil, validation("flowName is required")
	}

	if len(executionIDs) > maxCancelIDs {
		return nil, validation("executionIds accepts at most %d items", maxCancelIDs)
	}

	now := m.now()
	m.reportFinishedRuns(ctx, now)

	m.runMu.Lock()
	defer m.runMu.Unlock()

	if !m.flows.Has(flowName) {
		return nil, notFound("flow %s not found", flowName)
	}

	canceled := m.cancelRuns(flowName, executionIDs, now)

	var invalid []string

	for _, id := range executionIDs {
		if !slices.Contains(canceled, id) {
			invalid = append(invalid, id)
		}
	}

	return invalid, nil
}

// cancelRuns cancels the flow's in-progress runs, or only those in ids when there
// are any, and returns the ids it canceled. The caller holds runMu.
func (m *Mock) cancelRuns(flowName string, ids []string, now time.Time) []string {
	hist, _ := m.executions.Get(flowName)
	hist = slices.Clone(hist)

	var canceled []string

	for i := range hist {
		r := &hist[i]

		inProgress := !r.settled(now) && r.Interim == driver.ExecutionStatusInProgress
		if !inProgress || (len(ids) > 0 && !slices.Contains(ids, r.ExecutionID)) {
			continue
		}

		r.ExecutionStatus = driver.ExecutionStatusCanceled
		r.Interim, r.InterimAt = driver.ExecutionStatusCancelStarted, now
		r.LastUpdatedAt = now.Add(m.opts.SettleDuration(settle.DefaultFlowCancelSettle))
		r.ReportPending = false
		canceled = append(canceled, r.ExecutionID)
	}

	if len(canceled) > 0 {
		m.executions.Set(flowName, hist)
	}

	return canceled
}

// finishedRun is a completed run whose end is ready to be published.
type finishedRun struct {
	flow driver.Flow
	run  executionRecord
}

// takeFinishedRuns collects the runs that completed by now and marks them
// published, so each is reported exactly once.
func (m *Mock) takeFinishedRuns(now time.Time) []finishedRun {
	m.runMu.Lock()
	defer m.runMu.Unlock()

	var out []finishedRun

	due := func(r executionRecord) bool { return r.ReportPending && r.settled(now) }

	for name, hist := range m.executions.All() {
		if !slices.ContainsFunc(hist, due) {
			continue
		}

		flow, ok := m.flows.Get(name)
		if !ok {
			continue
		}

		hist = slices.Clone(hist)

		for i := range hist {
			if due(hist[i]) {
				hist[i].ReportPending = false
				out = append(out, finishedRun{flow: copyFlow(&flow), run: hist[i]})
			}
		}

		m.executions.Set(name, hist)
	}

	sort.SliceStable(out, func(i, j int) bool { return out[i].run.LastUpdatedAt.Before(out[j].run.LastUpdatedAt) })

	return out
}

// reportFinishedRuns publishes the end of every run that completed by now, and
// reports whether there was one.
func (m *Mock) reportFinishedRuns(ctx context.Context, now time.Time) bool {
	done := m.takeFinishedRuns(now)
	for i := range done {
		m.reportRunEnded(ctx, &done[i].flow, &done[i].run)
	}

	return len(done) > 0
}

// Tick publishes the end of the runs that completed by now. The serve scheduler
// calls it, so a run nobody polls is still reported; AppFlow calls that read runs
// publish too, so nothing has to call it.
func (m *Mock) Tick(_ context.Context, now time.Time) bool {
	return m.reportFinishedRuns(context.Background(), now.UTC())
}

// sameSchema reports whether two tasks blocks describe the same data schema: the
// same field mappings, data types and partition keys. Filter and Validate tasks do
// not shape the schema, and the order of the tasks carries no meaning.
func sameSchema(a, b json.RawMessage) bool {
	return slices.Equal(schemaTasks(a), schemaTasks(b))
}

// schemaTasks returns the canonical, sorted form of the schema-shaping tasks.
func schemaTasks(raw json.RawMessage) []string {
	var tasks []map[string]any
	if json.Unmarshal(raw, &tasks) != nil {
		return []string{string(raw)}
	}

	out := make([]string, 0, len(tasks))

	for _, t := range tasks {
		kind, _ := t["taskType"].(string)
		if strings.EqualFold(kind, "Filter") || strings.EqualFold(kind, "Validate") {
			continue
		}

		// Marshaling a map sorts its keys, so equal tasks encode equally.
		b, err := json.Marshal(t)
		if err != nil {
			continue
		}

		out = append(out, string(b))
	}

	sort.Strings(out)

	return out
}
