package asl

import (
	"context"
	"strings"
	"time"
)

// Integration resource prefixes and callback/sync suffixes.
const (
	servicePrefix     = "arn:aws:states:::"
	sdkPrefix         = "aws-sdk:"
	suffixWaitToken   = ".waitForTaskToken"
	suffixSync2       = ".sync:2"
	suffixSync        = ".sync"
	serviceLambda     = "lambda"
	serviceStates     = "states"
	actionStartExec   = "startExecution"
	resourcePartsMin  = 2
	sdkResourceParts  = 2
	activityMarker    = ":activity:"
	statesARNPrefix   = "arn:aws:states:"
	errTimeout        = "States.Timeout"
	errTaskFailed     = "States.TaskFailed"
	errRuntime        = "States.Runtime"
	errIntrinsic      = "States.IntrinsicFailure"
	statusSucceeded   = "SUCCEEDED"
	serviceSQS        = "sqs"
	serviceSNS        = "sns"
	serviceDynamoDB   = "dynamodb"
	timeoutCause      = "Task timed out"
	errCanceled       = "CloudEmu.ExecutionCanceled"
	keyExecutionArn   = "ExecutionArn"
	keyName           = "Name"
	keyStartDate      = "StartDate"
	keyInput          = "Input"
	keyIncluded       = "Included"
	childDescribeTime = "2006-01-02T15:04:05.000Z"
)

// taskKind classifies a Task Resource.
type taskKind int

const (
	kindLambdaARN taskKind = iota
	kindLambdaInvoke
	kindService
	kindActivity
)

// integrationPattern is the service-integration pattern a Resource asks for.
type integrationPattern int

const (
	patternRequestResponse integrationPattern = iota
	patternSync
	patternSync2
	patternWaitToken
)

// taskTarget is a parsed Task Resource.
type taskTarget struct {
	kind    taskKind
	pattern integrationPattern
	service string
	action  string
	sdk     bool
}

// CallError is a failed service call: Code is the ASL error name that feeds
// Retry/Catch (e.g. "DynamoDB.ConditionalCheckFailedException").
type CallError struct {
	Code  string
	Cause string
}

// ServiceCall is one request-response call to an optimized or aws-sdk
// integration. Params is the already-resolved Parameters object.
type ServiceCall struct {
	Service string
	Action  string
	SDK     bool
	Params  map[string]any
}

// ChildRun identifies a started child execution.
type ChildRun struct {
	ExecutionArn string
	StartDate    time.Time
}

// ChildOutcome is a finished child execution, as DescribeExecution reports it.
type ChildOutcome struct {
	ExecutionArn    string
	StateMachineArn string
	Name            string
	Status          string
	Input           string
	Output          string
	Error           string
	Cause           string
	StartDate       time.Time
	StopDate        time.Time
}

// CallbackSpec describes a task the interpreter parks until an external party
// answers: a .waitForTaskToken integration (ActivityArn empty) or an activity
// dispatched to GetActivityTask pollers (ActivityArn set, Input delivered).
type CallbackSpec struct {
	ExecArn     string
	StateName   string
	ActivityArn string
	Input       string
}

// TaskOutcomeKind says how a parked task ended.
type TaskOutcomeKind int

const (
	// OutcomeSuccess is SendTaskSuccess.
	OutcomeSuccess TaskOutcomeKind = iota
	// OutcomeFailure is SendTaskFailure.
	OutcomeFailure
	// OutcomeTimeout is TimeoutSeconds or HeartbeatSeconds elapsing.
	OutcomeTimeout
	// OutcomeCanceled is the execution being stopped.
	OutcomeCanceled
)

// TaskOutcome is the result of waiting on a parked task.
type TaskOutcome struct {
	Kind   TaskOutcomeKind
	Output string
	Error  string
	Cause  string
}

// PendingTask is a parked task. Token is what $$.Task.Token resolves to and what
// SendTaskSuccess/Failure/Heartbeat address.
type PendingTask interface {
	Token() string
	// Started reports whether an activity worker picked the task up.
	Started() bool
	// Wait blocks until the task is answered, timeout (0 = none) elapses, or
	// heartbeat (0 = none) goes unrenewed. The token is closed on return.
	Wait(ctx context.Context, timeout, heartbeat time.Duration) TaskOutcome
}

// Integrations is the seam the interpreter uses for every non-Lambda Task. The
// sfn Mock implements it over the SQS/SNS/DynamoDB drivers and its own
// execution store, so asl stays dependency-free.
type Integrations interface {
	CallService(ctx context.Context, call ServiceCall) (any, *CallError)
	StartExecution(ctx context.Context, stateMachineArn, name, input string) (ChildRun, *CallError)
	AwaitExecution(ctx context.Context, executionArn string) (ChildOutcome, error)
	// StopExecution aborts a child the parent no longer waits for.
	StopExecution(ctx context.Context, executionArn, errCode, cause string)
	NewCallback(spec CallbackSpec) PendingTask
}

// parseTarget classifies a Task Resource. ok is false for an unsupported one.
func parseTarget(res string) (taskTarget, bool) {
	switch {
	case isLambdaFunctionARN(res):
		return taskTarget{kind: kindLambdaARN}, true
	case isActivityARN(res):
		return taskTarget{kind: kindActivity, pattern: patternWaitToken}, true
	case strings.HasPrefix(res, servicePrefix):
		return parseServiceTarget(strings.TrimPrefix(res, servicePrefix))
	default:
		return taskTarget{}, false
	}
}

func isActivityARN(res string) bool {
	return strings.HasPrefix(res, statesARNPrefix) && strings.Contains(res, activityMarker) &&
		!strings.HasPrefix(res, servicePrefix)
}

func parseServiceTarget(rest string) (taskTarget, bool) {
	t := taskTarget{pattern: patternRequestResponse}

	switch {
	case strings.HasSuffix(rest, suffixWaitToken):
		t.pattern, rest = patternWaitToken, strings.TrimSuffix(rest, suffixWaitToken)
	case strings.HasSuffix(rest, suffixSync2):
		t.pattern, rest = patternSync2, strings.TrimSuffix(rest, suffixSync2)
	case strings.HasSuffix(rest, suffixSync):
		t.pattern, rest = patternSync, strings.TrimSuffix(rest, suffixSync)
	}

	parts := strings.Split(rest, ":")
	if parts[0] == strings.TrimSuffix(sdkPrefix, ":") {
		t.sdk = true
		parts = parts[1:]
	}

	if len(parts) != resourcePartsMin {
		return taskTarget{}, false
	}

	t.service, t.action = parts[0], parts[1]

	ok := validTarget(&t)

	return t, ok
}

// validTarget limits the integrations to the ones this build implements and
// sets the target's kind.
func validTarget(t *taskTarget) bool {
	if !t.sdk && t.service == serviceLambda && t.action == "invoke" {
		t.kind = kindLambdaInvoke

		return t.pattern == patternRequestResponse || t.pattern == patternWaitToken
	}

	t.kind = kindService

	if t.pattern == patternSync || t.pattern == patternSync2 {
		return isStartExecution(t)
	}

	return serviceSupported(t.service) && (t.sdk || serviceActionKnown(t.service, t.action))
}

func isStartExecution(t *taskTarget) bool {
	return !t.sdk && t.service == serviceStates && t.action == actionStartExec
}

func serviceSupported(service string) bool {
	switch service {
	case serviceSQS, serviceSNS, serviceDynamoDB, serviceStates:
		return true
	default:
		return false
	}
}

func serviceActionKnown(service, action string) bool {
	switch service {
	case serviceSQS:
		return action == "sendMessage"
	case serviceSNS:
		return action == "publish"
	case serviceDynamoDB:
		return action == "getItem" || action == "putItem" || action == "updateItem" || action == "deleteItem"
	default:
		return action == actionStartExec
	}
}

// NeedsBackground reports whether any state in the definition can block on an
// external party (a callback, activity or .sync integration). Such executions
// cannot be completed inline by StartExecution.
func NeedsBackground(def *StateMachineDef) bool {
	for _, st := range def.States {
		if stateNeedsBackground(st) {
			return true
		}
	}

	return false
}

func stateNeedsBackground(st *State) bool {
	if st.Type == TypeTask {
		if t, ok := parseTarget(st.Resource); ok && (t.kind == kindActivity || t.pattern != patternRequestResponse) {
			return true
		}
	}

	for _, b := range st.Branches {
		if NeedsBackground(b) {
			return true
		}
	}

	if p := st.processor(); p != nil {
		return NeedsBackground(p)
	}

	return false
}
