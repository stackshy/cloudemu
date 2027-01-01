package asl

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/services/sfn/driver"
)

// lambdaInvokeResource is the optimized Task integration ARN for a synchronous
// Lambda invoke; its Parameters carry FunctionName + Payload.
const lambdaInvokeResource = "arn:aws:states:::lambda:invoke"

// lambdaOKStatus is the StatusCode a successful lambda:invoke response envelope
// reports.
const lambdaOKStatus = 200

// taskHandler runs a Task state. The whole state, its InputPath/Parameters
// input pipeline, the recursion-guarded Lambda invoke, and its
// ResultSelector/ResultPath/OutputPath result pipeline, runs under Retry, so a
// matching Retrier re-runs the state (re-invoking the function) as real
// AWS does. Any failure the Retriers do not recover, INCLUDING a state-internal
// I/O-pipeline error (States.ParameterPathFailure / States.ResultPathMatchFailure
// / an unsupported Resource), is routed through the state's Catch: a matching
// Catcher transitions to its Next with the {Error,Cause} error output merged at
// its ResultPath; otherwise it propagates to ExecutionFailed.
func taskHandler(ctx context.Context, it *interp, st *State, raw any) (out any, next string, terminal bool, err error) {
	it.enterState(st, raw)

	out, se := it.runWithRetry(st, func() (any, *stateError) {
		return it.runTaskOnce(ctx, st, raw)
	})
	if se != nil {
		return catchOrFail(st, raw, se)
	}

	it.exitState(st, out)

	return out, st.Next, st.End, nil
}

// runTaskOnce is one Task attempt: it classifies the Resource, parks a callback
// token first when the integration needs one (so $$.Task.Token resolves inside
// Parameters), runs the input pipeline, performs the integration, then runs the
// result pipeline. Every failure is a *stateError so Retry/Catch see it.
func (it *interp) runTaskOnce(ctx context.Context, st *State, raw any) (any, *stateError) {
	tgt, ok := parseTarget(st.Resource)
	if !ok {
		return nil, &stateError{Code: errRuntime,
			Cause: fmt.Sprintf("unsupported Task Resource %q", st.Resource)}
	}

	if se := it.taskTimeouts(st, raw); se != nil {
		return nil, se
	}

	var pending PendingTask

	if tgt.pattern == patternWaitToken && tgt.kind != kindActivity {
		var se *stateError

		if pending, se = it.parkToken(st); se != nil {
			return nil, se
		}

		defer it.clearTaskToken()
	}

	input, se := it.stateInput(st, raw)
	if se != nil {
		return nil, se
	}

	result, se := it.dispatchTask(ctx, st, &tgt, input, pending)
	if se != nil {
		return nil, se
	}

	return it.resultPipeline(st, raw, result)
}

// dispatchTask performs the integration the parsed target names.
func (it *interp) dispatchTask(
	ctx context.Context, st *State, tgt *taskTarget, input any, pending PendingTask,
) (any, *stateError) {
	switch tgt.kind {
	case kindLambdaARN:
		return it.invokeLambdaTask(ctx, st, st.Resource, valueToBytes(input))
	case kindLambdaInvoke:
		funcRef, payload, err := optimizedLambdaCall(input)
		if err != nil {
			return nil, asStateError(err)
		}

		if pending != nil {
			return it.lambdaCallback(ctx, st, funcRef, payload, pending)
		}

		return it.invokeLambdaTask(ctx, st, funcRef, payload)
	case kindActivity:
		return it.runActivity(ctx, st, input)
	case kindService:
		return it.runService(ctx, st, tgt, input, pending)
	}

	return nil, &stateError{Code: errRuntime, Cause: "unknown Task kind"}
}

// lambdaCallback invokes the function (the token travels in Payload) and then
// parks until the callback arrives; the invoke result itself is discarded.
func (it *interp) lambdaCallback(
	ctx context.Context, st *State, funcRef string, payload []byte, pending PendingTask,
) (any, *stateError) {
	if _, se := it.invokeLambdaTask(ctx, st, funcRef, payload); se != nil {
		return nil, se
	}

	return it.awaitPending(ctx, st, pending, false)
}

// invokeLambdaTask performs one Lambda invocation attempt, emitting the
// LambdaFunctionScheduled/Started and Succeeded/Failed sub-events. With no seam
// wired (library-only construction) it echoes the payload as the result.
func (it *interp) invokeLambdaTask(ctx context.Context, st *State, funcRef string, payload []byte) (any, *stateError) {
	it.emit(historyLambdaScheduled(st, payload))
	it.emit(&driver.HistoryEvent{Type: "LambdaFunctionStarted"})

	if it.invokeLambda == nil {
		result := wrapTaskResult(st, payload)
		it.emit(historyLambdaSucceeded(result))

		return result, nil
	}

	type lambdaResult struct {
		out     []byte
		funcErr string
		err     error
	}

	lr, expired := lifecycle.CallWithTimeout(ctx, it.taskTimeout, func(c context.Context) lambdaResult {
		o, f, e := it.invokeLambda(c, funcRef, payload)
		return lambdaResult{o, f, e}
	})
	if expired {
		return nil, it.timedOut("LambdaFunctionTimedOut", st.Resource)
	}

	outBytes, funcErr, err := lr.out, lr.funcErr, lr.err
	if se := taskFailure(err, funcErr); se != nil {
		it.emit(historyLambdaFailed(se))

		return nil, se
	}

	result := wrapTaskResult(st, outBytes)
	it.emit(historyLambdaSucceeded(result))

	return result, nil
}

// taskFailure maps a transport error or a Lambda functionError to States.TaskFailed
// (feeding Retry/Catch), or returns nil when the invocation succeeded.
func taskFailure(err error, funcErr string) *stateError {
	switch {
	case err != nil:
		return &stateError{Code: errTaskFailed, Cause: err.Error()}
	case funcErr != "":
		return &stateError{Code: errTaskFailed, Cause: funcErr}
	default:
		return nil
	}
}

// optimizedLambdaCall extracts FunctionName and Payload from the Parameters of
// an arn:aws:states:::lambda:invoke Task.
func optimizedLambdaCall(params any) (funcRef string, payload []byte, err error) {
	m, ok := params.(map[string]any)
	if !ok {
		return "", nil, &stateError{Code: errRuntime,
			Cause: "lambda:invoke Task requires Parameters with FunctionName"}
	}

	fn, _ := m["FunctionName"].(string)
	if fn == "" {
		return "", nil, &stateError{Code: errRuntime,
			Cause: "lambda:invoke Task Parameters is missing FunctionName"}
	}

	return fn, valueToBytes(m["Payload"]), nil
}

// wrapTaskResult shapes the raw Lambda output into the state's result: the
// optimized lambda:invoke integration wraps it in the Lambda invoke response
// envelope, while the bare-ARN form yields the function output directly.
func wrapTaskResult(st *State, outBytes []byte) any {
	out := bytesToValue(outBytes)
	if st.Resource == lambdaInvokeResource || st.Resource == lambdaInvokeResource+suffixWaitToken {
		return map[string]any{"ExecutedVersion": "$LATEST", "Payload": out, "StatusCode": float64(lambdaOKStatus)}
	}

	return out
}

// isLambdaFunctionARN reports whether res is a bare Lambda function ARN.
func isLambdaFunctionARN(res string) bool {
	return strings.HasPrefix(res, "arn:aws:lambda:") && strings.Contains(res, ":function:")
}

// valueToBytes marshals a payload value to JSON, defaulting a nil/failed value
// to an empty object.
func valueToBytes(v any) []byte {
	if v == nil {
		return []byte(emptyObject)
	}

	b, err := json.Marshal(v)
	if err != nil {
		return []byte(emptyObject)
	}

	return b
}

// bytesToValue parses a JSON payload into a Go value, defaulting empty/invalid
// bytes to an empty object.
func bytesToValue(b []byte) any {
	if len(b) == 0 {
		return map[string]any{}
	}

	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return map[string]any{}
	}

	return v
}
