package asl

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/services/sfn/driver"
)

// defaultMaxSteps bounds the number of state transitions a single execution may
// make, so a Choice/Next cycle fails loudly instead of spinning forever.
const defaultMaxSteps = 10000

// defaultMaxNesting bounds how deeply Parallel/Map sub-state-machines may nest,
// so a pathological Parallel-in-Parallel definition fails loudly instead of
// exhausting the Go stack.
const defaultMaxNesting = 32

// handler evaluates one state. It returns the state's effective output, the name
// of the next state (empty when terminal), whether the execution terminates
// here (SUCCEEDED), or an error (mapped to ExecutionFailed). Each handler emits
// its own <Type>StateEntered/<Type>StateExited events; the walker emits the
// terminal ExecutionSucceeded/ExecutionFailed.
type handler func(ctx context.Context, it *interp, st *State, raw any) (out any, next string, terminal bool, err error)

// stateError is a run-time failure carrying the ASL error code and cause that
// surface on the ExecutionFailed event and the execution's Error/Cause.
type stateError struct {
	Code  string
	Cause string
}

func (e *stateError) Error() string { return e.Code + ": " + e.Cause }

// asStateError extracts a *stateError from err, mapping any other error to a
// generic States.Runtime failure.
func asStateError(err error) *stateError {
	var se *stateError
	if stderrors.As(err, &se) {
		return se
	}

	return &stateError{Code: errRuntime, Cause: err.Error()}
}

// LambdaInvoker invokes a Lambda function synchronously for a Task state. It
// returns the function's output payload; a non-empty functionError when the
// function ran but raised (mapped upstream to States.TaskFailed, feeding
// Retry/Catch); or a transport err. The sfn Mock wires a recursion-guarded
// adapter here so a Task->Lambda->StartExecution->Task cycle terminates at
// recursionguard.MaxDepth instead of overflowing the stack.
type LambdaInvoker func(ctx context.Context, functionARN string, payload []byte) (output []byte, functionError string, err error)

// RunInput carries the per-execution context the interpreter needs.
type RunInput struct {
	Input      string
	ExecArn    string
	ExecName   string
	SMArn      string
	SMName     string
	RoleArn    string
	StartTime  time.Time
	SettleBase time.Duration
	MaxSteps   int
	// InvokeLambda is the Task->Lambda seam. When nil (library-only
	// construction), a Task echoes its input so existing behavior is preserved.
	InvokeLambda LambdaInvoker
	// Integrations is the seam for non-Lambda Tasks (SQS/SNS/DynamoDB/Step
	// Functions, callbacks and activities). Nil fails those Tasks loudly.
	Integrations Integrations
	// OnEvent, when set, receives every history event as it is emitted so a
	// still-running execution can expose a live history.
	OnEvent func(driver.HistoryEvent)
	// BetweenStates, when set, is called between two top-level states, where
	// the run holds nothing and its history ends with a finished state.
	BetweenStates func()
	// Now, when set, advances event timestamps by the real time spent waiting on
	// a callback; nil keeps the purely virtual clock.
	Now func() time.Time
	// ResumeAt re-enters a previously failed run at this top-level state with
	// ResumeInput as that state's input, continuing PrevHistory (a redrive).
	// Redrive marks a resume; an empty ResumeAt then means "from StartAt with
	// Input". ResumeTime stamps the new events.
	Redrive     bool
	ResumeAt    string
	ResumeInput string
	// ResumePartial is the JSON array of already-completed branch/iteration
	// outputs of the resumed Parallel/Map state.
	ResumePartial string
	ResumeTime    time.Time
	PrevHistory   []driver.HistoryEvent
}

// RunResult is the outcome of interpreting a definition against an input.
type RunResult struct {
	Status    string
	Output    string
	Error     string
	Cause     string
	History   []driver.HistoryEvent
	WaitTotal time.Duration
	// FailedState and FailedInput identify the top-level state that failed and
	// the input it received, which is where a redrive resumes.
	FailedState string
	FailedInput string
	// FailedPartial is the JSON array of branch/iteration outputs that completed
	// before the failed Parallel/Map state failed ("" for other states).
	FailedPartial string
}

type interp struct {
	def        *StateMachineDef
	baseTime   time.Time
	offset     time.Duration
	waitTotal  time.Duration
	steps      int
	maxSteps   int
	depth      int
	maxNesting int
	hist       []driver.HistoryEvent
	lastID     int64
	ctxObj     map[string]any
	handlers   map[string]handler

	// invokeLambda is the Task->Lambda seam; nil means echo-input fallback.
	invokeLambda LambdaInvoker

	integ         Integrations
	taskTimeout   time.Duration
	taskHeartbeat time.Duration
	execArn       string
	onEvent       func(driver.HistoryEvent)
	betweenStates func()
	now           func() time.Time
	failedState   string
	failedInput   string
	curState      string // the top-level state that runs now, and its input
	curInput      any

	partialState string
	partial      []any
	resumeState  string
	resumeMemo   []any
}

// Run interprets def against the execution input, returning the terminal status,
// output (or error/cause), the full event history, and the accumulated Wait
// duration (used to extend the settle window under AsyncSettle).
func Run(ctx context.Context, def *StateMachineDef, in *RunInput) *RunResult {
	if ctx == nil {
		ctx = context.Background()
	}

	maxSteps := in.MaxSteps
	if maxSteps <= 0 {
		maxSteps = defaultMaxSteps
	}

	it := &interp{
		def:          def,
		baseTime:     in.StartTime,
		maxSteps:     maxSteps,
		maxNesting:   defaultMaxNesting,
		handlers:     buildHandlers(),
		invokeLambda: in.InvokeLambda,
		integ:        in.Integrations,
		execArn:      in.ExecArn,
		onEvent:      in.OnEvent,

		betweenStates: in.BetweenStates,
		now:           in.Now,
	}

	input := parseInput(in.Input)
	it.buildContext(in, input)

	// ExecutionStarted sits at the start instant; subsequent events sit at
	// baseTime+SettleBase (+Wait offsets), so the settle overlay hides them until
	// the execution's window elapses.
	startAt, startInput := it.def.StartAt, input

	if in.Redrive {
		if in.ResumeAt == "" {
			in.ResumeAt, in.ResumeInput = def.StartAt, in.Input
		}

		if !in.ResumeTime.IsZero() {
			it.baseTime = in.ResumeTime
		}

		it.hist = append(it.hist, in.PrevHistory...)
		if n := len(it.hist); n > 0 {
			it.lastID = it.hist[n-1].ID
		}

		startAt, startInput = in.ResumeAt, parseInput(in.ResumeInput)
		it.resumeState, it.resumeMemo = in.ResumeAt, parseMemo(in.ResumePartial)
		it.offset = in.SettleBase
		it.emit(&driver.HistoryEvent{Type: "ExecutionRedriven"})
	} else {
		it.emit(&driver.HistoryEvent{Type: "ExecutionStarted", Timestamp: in.StartTime, Input: emptyOr(in.Input)})
		it.offset = in.SettleBase
	}

	res := it.walkRecovered(ctx, startAt, startInput)
	res.History = it.hist
	res.FailedState, res.FailedInput = it.failedState, it.failedInput
	res.FailedPartial = it.failedPartialJSON()
	res.WaitTotal = it.waitTotal

	return res
}

func buildHandlers() map[string]handler {
	return map[string]handler{
		TypePass:     passHandler,
		TypeChoice:   choiceHandler,
		TypeWait:     waitHandler,
		TypeSucceed:  succeedHandler,
		TypeFail:     failHandler,
		TypeTask:     taskHandler,
		TypeParallel: parallelHandler,
		TypeMap:      mapHandler,
	}
}

// walkRecovered is walk with a panic turned into a failed execution. A parked
// run has its own goroutine, where a panic would stop the whole process.
func (it *interp) walkRecovered(ctx context.Context, startAt string, input any) (res *RunResult) {
	defer func() {
		if r := recover(); r != nil {
			it.noteResumePoint()
			res = it.fail(errRuntime, fmt.Sprintf("cloudemu: panic while running the state machine: %v", r))
		}
	}()

	return it.walk(ctx, startAt, input)
}

// noteResumePoint makes the running top-level state the one a redrive resumes at.
func (it *interp) noteResumePoint() {
	if it.curState != "" {
		it.failedState, it.failedInput = it.curState, toJSON(it.curInput)
	}
}

// walk runs the top-level state graph and maps its outcome to a RunResult with
// the terminal ExecutionSucceeded/ExecutionFailed event.
func (it *interp) walk(ctx context.Context, startAt string, input any) *RunResult {
	out, se := it.runGraph(ctx, startAt, it.def.States, input)
	if se != nil {
		return it.fail(se.Code, se.Cause)
	}

	return it.succeed(out)
}

// runGraph walks a state graph from startAt following Next/End until a terminal
// state, an unrecovered error, or a guard trips. It is shared by the top-level
// execution and by nested Parallel branches / Map iterations, so the step budget
// and history accumulator are common across the whole run and ctx (carrying the
// recursion-guard depth) threads into every handler.
func (it *interp) runGraph(ctx context.Context, startAt string, states map[string]*State, input any) (any, *stateError) {
	cur := startAt
	raw := input

	for {
		// Honor cancellation of the calling request (the ctx is also what the
		// Task->Lambda recursion guard rides on).
		if err := ctx.Err(); err != nil {
			return nil, &stateError{Code: errCanceled, Cause: err.Error()}
		}

		it.steps++
		if it.steps > it.maxSteps {
			return nil, &stateError{Code: "CloudEmu.StateTransitionLimitExceeded",
				Cause: fmt.Sprintf("execution exceeded the %d state-transition limit", it.maxSteps)}
		}

		st := states[cur]
		if st == nil {
			return nil, &stateError{Code: errRuntime, Cause: fmt.Sprintf("the definition has no state %q", cur)}
		}

		it.enterStateContext(st)

		out, next, terminal, err := it.runState(ctx, cur, st, raw)
		if err != nil {
			return nil, asStateError(err)
		}

		if terminal {
			return out, nil
		}

		if it.depth == 0 && it.betweenStates != nil {
			it.betweenStates()
		}

		raw = out
		cur = next
	}
}

// runState runs one state. A top-level state that fails, or that is stopped while
// it runs, does not count as done: a redrive runs it again.
func (it *interp) runState(ctx context.Context, name string, st *State, raw any) (out any, next string, terminal bool, err error) {
	run := it.handlers[st.Type]
	if it.depth > 0 {
		return run(ctx, it, st, raw)
	}

	it.curState, it.curInput = name, raw

	out, next, terminal, err = run(ctx, it, st, raw)
	if err != nil || ctx.Err() != nil {
		it.noteResumePoint()
	}

	return out, next, terminal, err
}

// enterNesting bounds Parallel/Map nesting depth, failing loudly before the Go
// stack can be exhausted by a pathological definition.
func (it *interp) enterNesting() *stateError {
	it.depth++
	if it.depth > it.maxNesting {
		return &stateError{Code: "CloudEmu.ExecutionNestingLimitExceeded",
			Cause: fmt.Sprintf("execution exceeded the %d Parallel/Map nesting limit", it.maxNesting)}
	}

	return nil
}

func (it *interp) leaveNesting() { it.depth-- }

func (it *interp) succeed(out any) *RunResult {
	s := toJSON(out)
	it.emit(&driver.HistoryEvent{Type: "ExecutionSucceeded", Output: s})

	return &RunResult{Status: driver.ExecStatusSucceeded, Output: s}
}

func (it *interp) fail(code, cause string) *RunResult {
	it.emit(&driver.HistoryEvent{Type: "ExecutionFailed", Error: code, Cause: cause})

	return &RunResult{Status: driver.ExecStatusFailed, Error: code, Cause: cause}
}

// emit assigns the monotonic ID, chains PreviousEventID, and fills the virtual
// timestamp (baseTime+offset) when the caller left it zero.
func (it *interp) emit(ev *driver.HistoryEvent) {
	it.lastID++
	ev.ID = it.lastID

	if it.lastID > 1 {
		ev.PreviousEventID = it.lastID - 1
	}

	if ev.Timestamp.IsZero() {
		ev.Timestamp = it.baseTime.Add(it.offset)
	}

	it.hist = append(it.hist, *ev)

	if it.onEvent != nil {
		it.onEvent(*ev)
	}
}

// syncClock advances the virtual timestamp offset by the real time spent
// waiting, when a real clock was supplied.
func (it *interp) syncClock() {
	if it.now == nil {
		return
	}

	if d := it.now().Sub(it.baseTime); d > it.offset {
		it.offset = d
	}
}

func (it *interp) enterState(st *State, input any) {
	it.emit(&driver.HistoryEvent{Type: st.Type + "StateEntered", StateName: st.name, Input: toJSON(input)})
}

func (it *interp) exitState(st *State, output any) {
	it.emit(&driver.HistoryEvent{Type: st.Type + "StateExited", StateName: st.name, Output: toJSON(output)})
}

func (it *interp) buildContext(in *RunInput, input any) {
	it.ctxObj = map[string]any{
		"Execution": map[string]any{
			"Id": in.ExecArn, "Input": input, "Name": in.ExecName,
			"RoleArn": in.RoleArn, "StartTime": in.StartTime.UTC().Format(time.RFC3339),
		},
		"State":        map[string]any{"Name": "", "EnteredTime": ""},
		"StateMachine": map[string]any{"Id": in.SMArn, "Name": in.SMName},
	}
}

func (it *interp) enterStateContext(st *State) {
	sc, _ := it.ctxObj["State"].(map[string]any)
	if sc == nil {
		return
	}

	sc["Name"] = st.name
	sc["EnteredTime"] = it.baseTime.Add(it.offset).UTC().Format(time.RFC3339)
}

// resolvePath evaluates a JSONPath against the state input, or against the $$
// context object when the path is $$-prefixed.
func (it *interp) resolvePath(path string, input any) (value any, present bool, err error) {
	if strings.HasPrefix(path, "$$") {
		return evalPath("$"+path[2:], it.ctxObj)
	}

	return evalPath(path, input)
}

func parseInput(s string) any {
	if strings.TrimSpace(s) == "" {
		return map[string]any{}
	}

	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return map[string]any{}
	}

	return v
}

func emptyOr(s string) string {
	if strings.TrimSpace(s) == "" {
		return emptyObject
	}

	return s
}

func toJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return emptyObject
	}

	return string(b)
}
