package appflow

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/appflow/driver"
)

// initialSchemaVersion is the schema version of a newly created flow.
const initialSchemaVersion = 1

// CreateFlow provisions a new flow with a stable flowArn, an Active status, and
// create/update timestamps. The configuration blocks are carried verbatim so a
// DescribeFlow reflects exactly what the caller sent. A flow name already in use
// yields a ConflictException.
func (m *Mock) CreateFlow(_ context.Context, in *driver.CreateFlowInput) (*driver.Flow, error) {
	if in.FlowName == "" {
		return nil, validation("flowName is required")
	}

	src, dst, trigger := summarizeConnectorTypes(in.Extra)
	now := m.now()

	// A scheduled or event-triggered flow stays Draft until StartFlow activates
	// it; an on-demand flow is Active from creation.
	status := driver.FlowStatusActive
	if trigger != driver.TriggerOnDemand {
		status = driver.FlowStatusDraft
	}

	flow := driver.Flow{
		FlowName:                 in.FlowName,
		FlowArn:                  m.flowARN(in.FlowName),
		Description:              in.Description,
		KmsArn:                   in.KmsArn,
		FlowStatus:               status,
		SourceConnectorType:      src,
		DestinationConnectorType: dst,
		TriggerType:              trigger,
		CreatedAt:                now,
		LastUpdatedAt:            now,
		CreatedBy:                m.createdBy(),
		LastUpdatedBy:            m.createdBy(),
		Tags:                     copyTags(in.Tags),
		Extra:                    copyExtra(in.Extra),
		SchemaVersion:            initialSchemaVersion,
	}

	if !m.flows.SetIfAbsent(in.FlowName, flow) {
		return nil, conflict("flow %s already exists", in.FlowName)
	}

	out := copyFlow(&flow)

	return &out, nil
}

// DescribeFlow returns a copy of the flow. The stored flowArn, flowStatus,
// createdAt, and createdBy are returned unchanged so repeated reads never drift.
func (m *Mock) DescribeFlow(ctx context.Context, flowName string) (*driver.Flow, error) {
	m.reportFinishedRuns(ctx, m.now())

	f, ok := m.flows.Get(flowName)
	if !ok {
		return nil, notFound("flow %s not found", flowName)
	}

	out := copyFlow(&f)
	out.LastRun = m.lastRun(flowName)

	return &out, nil
}

// UpdateFlow replaces the mutable configuration of a flow while preserving the
// computed flowArn, flowStatus, createdAt, createdBy, kmsArn, and tags. It bumps
// lastUpdatedAt, refreshes the derived connector/trigger summary, and raises
// schemaVersion when the field mappings, data types or partition keys change.
func (m *Mock) UpdateFlow(_ context.Context, in *driver.UpdateFlowInput) (*driver.Flow, error) {
	var updated driver.Flow

	ok := m.flows.Update(in.FlowName, func(f driver.Flow) driver.Flow {
		src, dst, trigger := summarizeConnectorTypes(in.Extra)

		if !sameSchema(f.Extra["tasks"], in.Extra["tasks"]) {
			f.SchemaVersion++
		}

		f.Description = in.Description
		f.Extra = copyExtra(in.Extra)
		f.SourceConnectorType = src
		f.DestinationConnectorType = dst
		f.TriggerType = trigger
		f.LastUpdatedAt = m.now()
		f.LastUpdatedBy = m.createdBy()

		updated = f

		return f
	})
	if !ok {
		return nil, notFound("flow %s not found", in.FlowName)
	}

	out := copyFlow(&updated)

	return &out, nil
}

// DeleteFlow removes a flow and its run history. A flow that is in use yields a
// ConflictException unless forceDelete is set: an Active scheduled or
// event-triggered flow, or any flow with a run still going.
func (m *Mock) DeleteFlow(ctx context.Context, flowName string, forceDelete bool) error {
	now := m.now()
	m.reportFinishedRuns(ctx, now)

	m.runMu.Lock()
	defer m.runMu.Unlock()

	f, ok := m.flows.Get(flowName)
	if !ok {
		return notFound("flow %s not found", flowName)
	}

	if !forceDelete {
		if f.FlowStatus == driver.FlowStatusActive && f.TriggerType != driver.TriggerOnDemand {
			return conflict("flow %s is Active; stop it or set forceDelete", flowName)
		}

		if m.hasActiveRun(flowName, now) {
			return conflict("flow %s has a run in progress; cancel it or set forceDelete", flowName)
		}
	}

	m.flows.Delete(flowName)
	m.executions.Delete(flowName)

	return nil
}

// ListFlows returns a deterministic, deep-copied page of the flows.
func (m *Mock) ListFlows(ctx context.Context, page driver.Page) ([]driver.Flow, string, error) {
	m.reportFinishedRuns(ctx, m.now())

	stored := m.flows.SortedValues()
	start, end, next := paginate(len(stored), page)

	out := make([]driver.Flow, 0, end-start)

	for i := start; i < end; i++ {
		f := copyFlow(&stored[i])
		f.LastRun = m.lastRun(f.FlowName)
		out = append(out, f)
	}

	return out, next, nil
}

// StartFlow runs an on-demand flow, recording an execution and returning its id,
// or activates a scheduled/event flow, which has no execution id until its
// trigger fires. No data is transferred: this is a control-plane-only surface.
func (m *Mock) StartFlow(ctx context.Context, flowName string) (*driver.Flow, string, error) {
	m.reportFinishedRuns(ctx, m.now())

	flow, run, err := m.activate(flowName)
	if err != nil {
		return nil, "", err
	}

	if run == nil {
		return flow, "", nil
	}

	m.reportRunStarted(ctx, flow, run)

	if !run.ReportPending {
		m.reportRunEnded(ctx, flow, run)
	}

	return flow, run.ExecutionID, nil
}

// activate marks the flow Active and, for an on-demand flow, records its new run.
func (m *Mock) activate(flowName string) (*driver.Flow, *executionRecord, error) {
	m.runMu.Lock()
	defer m.runMu.Unlock()

	var out driver.Flow

	ok := m.flows.Update(flowName, func(f driver.Flow) driver.Flow {
		f.FlowStatus = driver.FlowStatusActive
		out = copyFlow(&f)

		return f
	})
	if !ok {
		return nil, nil, notFound("flow %s not found", flowName)
	}

	if out.TriggerType != driver.TriggerOnDemand {
		return &out, nil, nil
	}

	run := m.recordRun(flowName)

	return &out, &run, nil
}

// StopFlow suspends a scheduled or event-triggered flow. On-demand flows have
// nothing to stop and yield an UnsupportedOperationException.
func (m *Mock) StopFlow(_ context.Context, flowName string) (*driver.Flow, error) {
	cur, found := m.flows.Get(flowName)
	if !found {
		return nil, notFound("flow %s not found", flowName)
	}

	if cur.TriggerType == driver.TriggerOnDemand {
		return nil, unsupported("flow %s is OnDemand and cannot be stopped", flowName)
	}

	var stopped driver.Flow

	ok := m.flows.Update(flowName, func(f driver.Flow) driver.Flow {
		f.FlowStatus = driver.FlowStatusSuspended
		stopped = f

		return f
	})
	if !ok {
		return nil, notFound("flow %s not found", flowName)
	}

	out := copyFlow(&stopped)

	return &out, nil
}
