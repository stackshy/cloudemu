package asl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/stackshy/cloudemu/v2/services/sfn/driver"
)

// History event types for service integrations and activities.
const (
	evTaskScheduled     = "TaskScheduled"
	evTaskStarted       = "TaskStarted"
	evTaskSubmitted     = "TaskSubmitted"
	evTaskSucceeded     = "TaskSucceeded"
	evTaskFailed        = "TaskFailed"
	evTaskTimedOut      = "TaskTimedOut"
	evActivityScheduled = "ActivityScheduled"
	evActivityStarted   = "ActivityStarted"
	evActivitySucceeded = "ActivitySucceeded"
	evActivityFailed    = "ActivityFailed"
	evActivityTimedOut  = "ActivityTimedOut"
)

// parkToken registers a callback token for a .waitForTaskToken Task and exposes
// it as $$.Task.Token.
func (it *interp) parkToken(st *State) (PendingTask, *stateError) {
	if it.integ == nil {
		return nil, &stateError{Code: errRuntime, Cause: "callback integrations are not available"}
	}

	p := it.integ.NewCallback(CallbackSpec{ExecArn: it.execArn, StateName: st.name})
	it.ctxObj["Task"] = map[string]any{"Token": p.Token()}

	return p, nil
}

func (it *interp) clearTaskToken() { delete(it.ctxObj, "Task") }

// taskTimeouts resolves the state's TimeoutSeconds/HeartbeatSeconds (or their
// ...Path forms, evaluated against the state input) into it.taskTimeout and
// it.taskHeartbeat; 0 means no limit.
func (it *interp) taskTimeouts(st *State, raw any) *stateError {
	var se *stateError

	if it.taskTimeout, se = it.secondsField(st.TimeoutSeconds, st.TimeoutSecondsPath, raw); se != nil {
		return se
	}

	it.taskHeartbeat, se = it.secondsField(st.HeartbeatSeconds, st.HeartbeatSecondsPath, raw)

	return se
}

func (it *interp) secondsField(fixed *int, path string, raw any) (time.Duration, *stateError) {
	if path == "" {
		if fixed == nil || *fixed <= 0 {
			return 0, nil
		}

		return time.Duration(*fixed) * time.Second, nil
	}

	v, present, err := it.resolvePath(path, raw)
	if err != nil || !present {
		return 0, &stateError{Code: errRuntime, Cause: fmt.Sprintf("timeout path %q could not be resolved", path)}
	}

	f, ok := toFloat(v)
	if !ok || f <= 0 {
		return 0, &stateError{Code: errRuntime, Cause: fmt.Sprintf("timeout path %q must yield a positive number", path)}
	}

	return time.Duration(f * float64(time.Second)), nil
}

// callWithTimeout runs fn, giving up with timedOut=true when d (0 = none)
// elapses first. The abandoned call keeps running but its result is dropped, and
// it must not touch interpreter state. A panic in fn is raised again here, on the
// interpreter's goroutine, which turns it into a failed execution.
func callWithTimeout[T any](ctx context.Context, d time.Duration, fn func(context.Context) T) (res T, timedOut bool) {
	if d <= 0 {
		return fn(ctx), false
	}

	cctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()

	type outcome struct {
		res      T
		panicked any
	}

	ch := make(chan outcome, 1)

	go func() {
		var o outcome

		defer func() {
			o.panicked = recover()
			ch <- o
		}()

		o.res = fn(cctx)
	}()

	select {
	case o := <-ch:
		if o.panicked != nil {
			panic(o.panicked)
		}

		return o.res, false
	case <-cctx.Done():
		return res, ctx.Err() == nil
	}
}

// timedOut records the state's TaskTimedOut-style event and returns the
// States.Timeout error.
func (it *interp) timedOut(evType, resource string) *stateError {
	it.emit(&driver.HistoryEvent{Type: evType, Resource: resource, Error: errTimeout, Cause: timeoutCause})

	return &stateError{Code: errTimeout, Cause: timeoutCause}
}

// awaitPending parks on a callback/activity token until it is answered, applying
// the state's TimeoutSeconds/HeartbeatSeconds, and maps the outcome to the task
// result or a *stateError (States.Timeout on expiry).
func (it *interp) awaitPending(ctx context.Context, st *State, p PendingTask, activity bool) (any, *stateError) {
	out := p.Wait(ctx, it.taskTimeout, it.taskHeartbeat)

	it.syncClock()

	if activity && p.Started() {
		it.emit(&driver.HistoryEvent{Type: evActivityStarted})
	}

	switch out.Kind {
	case OutcomeSuccess:
		it.emit(&driver.HistoryEvent{Type: pick(activity, evActivitySucceeded, evTaskSucceeded),
			Resource: st.Resource, Output: out.Output})

		return bytesToValue([]byte(out.Output)), nil
	case OutcomeFailure:
		code := out.Error
		if code == "" {
			code = errTaskFailed
		}

		it.emit(&driver.HistoryEvent{Type: pick(activity, evActivityFailed, evTaskFailed),
			Resource: st.Resource, Error: code, Cause: out.Cause})

		return nil, &stateError{Code: code, Cause: out.Cause}
	case OutcomeTimeout:
		it.emit(&driver.HistoryEvent{Type: pick(activity, evActivityTimedOut, evTaskTimedOut),
			Resource: st.Resource, Error: errTimeout, Cause: out.Cause})

		return nil, &stateError{Code: errTimeout, Cause: out.Cause}
	case OutcomeCanceled:
		return nil, &stateError{Code: errCanceled, Cause: "the execution was stopped"}
	}

	return nil, &stateError{Code: errRuntime, Cause: "unknown task outcome"}
}

func pick(cond bool, a, b string) string {
	if cond {
		return a
	}

	return b
}

// runActivity dispatches the effective input to GetActivityTask pollers and
// parks until a worker answers.
func (it *interp) runActivity(ctx context.Context, st *State, input any) (any, *stateError) {
	if it.integ == nil {
		return nil, &stateError{Code: errRuntime, Cause: "activity integrations are not available"}
	}

	in := toJSON(input)
	it.emit(&driver.HistoryEvent{Type: evActivityScheduled, Resource: st.Resource, Input: in})

	p := it.integ.NewCallback(CallbackSpec{
		ExecArn: it.execArn, StateName: st.name, ActivityArn: st.Resource, Input: in,
	})

	return it.awaitPending(ctx, st, p, true)
}

// runService runs an SQS/SNS/DynamoDB/Step Functions integration in the
// request-response, .sync/.sync:2 or .waitForTaskToken pattern.
func (it *interp) runService(
	ctx context.Context, st *State, tgt *taskTarget, input any, pending PendingTask,
) (any, *stateError) {
	if it.integ == nil {
		return nil, &stateError{Code: errRuntime, Cause: "service integrations are not available"}
	}

	params, _ := input.(map[string]any)
	if params == nil {
		params = map[string]any{}
	}

	it.emit(&driver.HistoryEvent{Type: evTaskScheduled, Resource: st.Resource, Input: toJSON(params)})
	it.emit(&driver.HistoryEvent{Type: evTaskStarted, Resource: st.Resource})

	if tgt.service == serviceStates && tgt.action == actionStartExec {
		return it.runChild(ctx, st, tgt, params, pending)
	}

	type callResult struct {
		res any
		ce  *CallError
	}

	cr, expired := callWithTimeout(ctx, it.taskTimeout, func(c context.Context) callResult {
		r, e := it.integ.CallService(c, ServiceCall{Service: tgt.service, Action: tgt.action, SDK: tgt.sdk, Params: params})
		return callResult{r, e}
	})
	if expired {
		return nil, it.timedOut(evTaskTimedOut, st.Resource)
	}

	res, ce := cr.res, cr.ce
	if ce != nil {
		return nil, it.taskFailed(st, ce)
	}

	if pending != nil {
		it.emit(&driver.HistoryEvent{Type: evTaskSubmitted, Resource: st.Resource, Output: toJSON(res)})

		return it.awaitPending(ctx, st, pending, false)
	}

	it.emit(&driver.HistoryEvent{Type: evTaskSucceeded, Resource: st.Resource, Output: toJSON(res)})

	return res, nil
}

func (it *interp) taskFailed(st *State, ce *CallError) *stateError {
	it.emit(&driver.HistoryEvent{Type: evTaskFailed, Resource: st.Resource, Error: ce.Code, Cause: ce.Cause})

	return &stateError{Code: ce.Code, Cause: ce.Cause}
}

// runChild is states:startExecution in its request-response, .sync, .sync:2 and
// .waitForTaskToken patterns.
func (it *interp) runChild(
	ctx context.Context, st *State, tgt *taskTarget, params map[string]any, pending PendingTask,
) (any, *stateError) {
	arn, _ := params["StateMachineArn"].(string)
	name, _ := params[keyName].(string)

	run, ce := it.integ.StartExecution(ctx, arn, name, childInput(params[keyInput]))
	if ce != nil {
		return nil, it.taskFailed(st, ce)
	}

	startResult := map[string]any{keyExecutionArn: run.ExecutionArn, keyStartDate: isoTime(run.StartDate)}

	switch tgt.pattern {
	case patternWaitToken:
		it.emit(&driver.HistoryEvent{Type: evTaskSubmitted, Resource: st.Resource, Output: toJSON(startResult)})

		return it.awaitPending(ctx, st, pending, false)
	case patternSync, patternSync2:
		return it.awaitChild(ctx, st, tgt, run.ExecutionArn)
	case patternRequestResponse:
		it.emit(&driver.HistoryEvent{Type: evTaskSucceeded, Resource: st.Resource, Output: toJSON(startResult)})

		return startResult, nil
	}

	return nil, &stateError{Code: errRuntime, Cause: "unknown integration pattern"}
}

// awaitChild blocks until the child execution closes and shapes its description
// as the .sync result; a non-SUCCEEDED child fails the Task.
func (it *interp) awaitChild(ctx context.Context, st *State, tgt *taskTarget, execArn string) (any, *stateError) {
	wctx := ctx

	if d := it.taskTimeout; d > 0 {
		var cancel context.CancelFunc

		wctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}

	child, err := it.integ.AwaitExecution(wctx, execArn)
	it.syncClock()

	if err != nil {
		// The parent no longer waits: a real StopExecution or a Task timeout aborts
		// the child, as real Step Functions does. The owner tearing the run down
		// (Close/Restore, a different cancel cause) leaves the child's record alone.
		timedOut := ctx.Err() == nil
		if timedOut || errors.Is(context.Cause(ctx), context.Canceled) {
			cause := "the parent execution was stopped while waiting on this child"
			if timedOut {
				cause = "the parent Task timed out while waiting on this child"
			}

			it.integ.StopExecution(context.WithoutCancel(ctx), execArn, "States.ParentAborted", cause)
		}

		if ctx.Err() == nil {
			it.emit(&driver.HistoryEvent{Type: evTaskTimedOut, Resource: st.Resource, Error: errTimeout})

			return nil, &stateError{Code: errTimeout, Cause: "the child execution did not close within TimeoutSeconds"}
		}

		return nil, &stateError{Code: errCanceled, Cause: err.Error()}
	}

	desc := childDescription(&child, tgt.pattern == patternSync2)
	if child.Status != statusSucceeded {
		return nil, it.taskFailed(st, &CallError{Code: errTaskFailed, Cause: toJSON(desc)})
	}

	it.emit(&driver.HistoryEvent{Type: evTaskSucceeded, Resource: st.Resource, Output: toJSON(desc)})

	return desc, nil
}

func childDescription(c *ChildOutcome, parseOutput bool) map[string]any {
	d := map[string]any{
		keyExecutionArn: c.ExecutionArn, "StateMachineArn": c.StateMachineArn, keyName: c.Name,
		"Status": c.Status, keyStartDate: isoTime(c.StartDate), "StopDate": isoTime(c.StopDate),
		keyInput: c.Input, "InputDetails": map[string]any{keyIncluded: true},
		"OutputDetails": map[string]any{keyIncluded: true},
	}

	if c.Output != "" {
		if parseOutput {
			d["Output"] = bytesToValue([]byte(c.Output))
		} else {
			d["Output"] = c.Output
		}
	}

	if c.Error != "" {
		d["Error"] = c.Error
	}

	if c.Cause != "" {
		d["Cause"] = c.Cause
	}

	return d
}

// childInput renders the Input parameter: a string is passed verbatim, any other
// value is JSON-encoded, and an absent one defaults to {}.
func childInput(v any) string {
	switch t := v.(type) {
	case nil:
		return emptyObject
	case string:
		return t
	default:
		b, err := json.Marshal(t)
		if err != nil {
			return emptyObject
		}

		return string(b)
	}
}

func isoTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}

	return t.UTC().Format(childDescribeTime)
}
