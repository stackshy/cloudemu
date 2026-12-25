package sfn

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	"github.com/stackshy/cloudemu/v2/internal/regionctx"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/providers/aws/sfn/asl"
	"github.com/stackshy/cloudemu/v2/services/sfn/driver"
)

// runSpec is everything needed to run (or resume) one execution's interpreter.
type runSpec struct {
	definition string
	input      asl.RunInput
}

// needsBackground reports whether the definition can park on a callback,
// activity or .sync wait, in which case StartExecution cannot finish it inline.
func needsBackground(definition string) bool {
	def, err := asl.Parse(definition)
	if err != nil {
		return false
	}

	return asl.NeedsBackground(def)
}

// expressIntegrations is the integration seam of EXPRESS and StartSyncExecution
// runs, which cannot park on a callback: those Tasks fail instead of blocking.
type expressIntegrations struct{ asl.Integrations }

func (expressIntegrations) NewCallback(asl.CallbackSpec) asl.PendingTask { return unsupportedTask{} }

type unsupportedTask struct{}

func (unsupportedTask) Token() string { return "" }
func (unsupportedTask) Started() bool { return false }
func (unsupportedTask) Wait(context.Context, time.Duration, time.Duration) asl.TaskOutcome {
	return asl.TaskOutcome{Kind: asl.OutcomeFailure, Error: errStatesRuntime,
		Cause: "callback and activity integrations are not supported in EXPRESS workflows"}
}

// errMockClosed is the cancel cause of runs torn down by Close or Restore; such
// a run leaves the execution record untouched.
var errMockClosed = errors.New("sfn: mock closed")

// runSet owns the background interpreter goroutines of one generation of the
// mock: every run's context derives from ctx and wg tracks the goroutines.
type runSet struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	wg     sync.WaitGroup
}

func newRunSet() *runSet {
	ctx, cancel := context.WithCancelCause(context.Background())

	return &runSet{ctx: ctx, cancel: cancel}
}

// runHandle is one run (generation) of one execution: its own context, cancel
// and done channel, so a stale run can never act on a newer one's record.
type runHandle struct {
	set    *runSet
	ctx    context.Context
	cancel context.CancelCauseFunc
	done   chan struct{}
	once   sync.Once
}

// callerContext returns a context for a run on the caller's goroutine: it has the
// caller's values and cancellation, and ends with h. h.cancel then cancels it
// before it returns, so a stopped run does not enter another state.
func (h *runHandle) callerContext(ctx context.Context) context.Context {
	rc, cancel := context.WithCancel(ctx)
	unhook := context.AfterFunc(h.ctx, cancel)
	cancelRun := h.cancel

	h.cancel = func(cause error) {
		cancelRun(cause)
		cancel()
		unhook()
	}

	return rc
}

func (h *runHandle) finish() { h.once.Do(func() { close(h.done) }) }

// newRun registers a run under the mock's current run set. The run context
// carries the caller's recursion depth and region but not its cancellation.
func (m *Mock) newRun(ctx context.Context) *runHandle {
	m.runMu.Lock()
	set := m.runs
	set.wg.Add(1)
	m.runMu.Unlock()

	base := regionctx.WithRegion(set.ctx, regionctx.RegionOr(ctx, m.opts.Region))
	base = recursionguard.WithDepth(base, recursionguard.Depth(ctx))
	rc, cancel := context.WithCancelCause(base)

	return &runHandle{set: set, ctx: rc, cancel: cancel, done: make(chan struct{})}
}

// cancelRuns cancels every background run and waits for the goroutines to exit.
// Canceled runs leave their execution records untouched. The mock stays usable.
func (m *Mock) cancelRuns() {
	m.runMu.Lock()
	old := m.runs
	m.runs = newRunSet()
	m.runMu.Unlock()

	old.cancel(errMockClosed)
	old.wg.Wait()
}

// Close stops every background execution and waits for their goroutines.
func (m *Mock) Close() error {
	m.cancelRuns()

	return nil
}

// startBackground registers a RUNNING execution and runs its interpreter on a
// goroutine, so StartExecution returns immediately while the run parks on its
// callback/activity/.sync wait. The execution's history streams in live.
func (m *Mock) startBackground(
	ctx context.Context, in *driver.StartExecutionInput, spec *runSpec, arn, name string, now time.Time,
) (*driver.Execution, error) {
	h := m.newRun(ctx)

	ed := &execData{
		exec: driver.Execution{
			ARN: arn, Name: name, StateMachineArn: in.StateMachineArn, Status: driver.ExecStatusRunning,
			Input: in.Input, StartDate: now, Definition: spec.definition,
		},
		running: true, run: h, closeEmitted: true,
	}

	if !m.executions.SetIfAbsent(arn, ed) {
		h.cancel(nil)
		h.finish()
		h.set.wg.Done()

		return m.idempotentReuse(arn, name, driver.TypeStandard, in.Input, true, now)
	}

	m.emitStartedMetric(ctx, in.StateMachineArn, now)

	awaitParked(ctx, m.launch(ctx, ed, h, spec, ""))

	return snapshotExec(ed), nil
}

// awaitParked waits for ch with the caller's write scope parked: the run that
// closes ch changes state on its own goroutine, so the caller holds nothing
// while it waits.
func awaitParked(ctx context.Context, ch <-chan struct{}) {
	resume := snapshot.Park(ctx)
	defer resume()

	<-ch
}

func snapshotExec(ed *execData) *driver.Execution {
	ed.mu.RLock()
	defer ed.mu.RUnlock()

	out := ed.exec

	return &out
}

// launch starts the interpreter goroutine for run h of ed (already marked
// running with h installed) and returns a channel closed once its first history
// event is recorded and its RUNNING status event published. prefix is the
// close-metric prefix ("" or redrivenPrefix).
func (m *Mock) launch(ctx context.Context, ed *execData, h *runHandle, spec *runSpec, prefix string) <-chan struct{} {
	first := make(chan struct{})
	in := spec.input
	in.Integrations = m.integrations()
	in.Now = m.now
	announce := m.streamHistory(context.WithoutCancel(ctx), ed, h, &in, func() { close(first) })

	go func() {
		defer h.set.wg.Done()
		defer h.finish()
		defer announce()

		res := interpret(h.ctx, spec.definition, &in)

		announce()
		m.finishBackground(context.WithoutCancel(ctx), ed, h, res, prefix)
	}()

	return first
}

// streamHistory makes in's events show up in ed's history while run h goes on.
// After the first event it publishes the RUNNING status event and calls started,
// before the run enters a state, so the event precedes whatever closes the
// execution. The returned func does the same for a run that recorded no event.
func (m *Mock) streamHistory(
	ctx context.Context, ed *execData, h *runHandle, in *asl.RunInput, started func(),
) (announce func()) {
	running := snapshotExec(ed)

	announce = sync.OnceFunc(func() {
		defer started()

		m.emitExecutionStatus(ctx, running, driver.ExecStatusRunning)
	})

	in.OnEvent = func(ev driver.HistoryEvent) {
		ed.mu.Lock()
		if ed.run == h && ed.exec.Status == driver.ExecStatusRunning {
			ed.exec.History = append(ed.exec.History, ev)
		}
		ed.mu.Unlock()

		announce()
	}

	return announce
}

// recordResumePoint keeps where run res ended for the next redrive. A stopped run
// that recorded none keeps the one it started from. The caller holds ed.mu.
func (ed *execData) recordResumePoint(res *asl.RunResult) {
	if ed.exec.Status != driver.ExecStatusRunning && res.FailedState == "" {
		return
	}

	ed.exec.FailedState, ed.exec.FailedStateInput, ed.exec.FailedStatePartial = res.FailedState, res.FailedInput, res.FailedPartial
}

// finishBackground records run h's outcome unless the execution was stopped
// meanwhile (then only the resume point is kept), publishes the close side
// effects, and does nothing at all when h is stale (a redrive replaced it) or
// the mock is shutting down.
func (m *Mock) finishBackground(ctx context.Context, ed *execData, h *runHandle, res *asl.RunResult, prefix string) {
	ed.mu.Lock()

	if ed.run != h || errors.Is(context.Cause(h.ctx), errMockClosed) {
		ed.mu.Unlock()
		return
	}

	stopped := ed.exec.Status != driver.ExecStatusRunning
	ed.recordResumePoint(res)

	if !stopped {
		ed.exec.Status, ed.exec.Output, ed.exec.Error, ed.exec.Cause = res.Status, res.Output, res.Error, res.Cause
		ed.exec.StopDate = m.now()
		ed.exec.History = res.History
	}

	ed.running = false
	ed.settle = settle.Window{}
	closed := ed.exec

	ed.mu.Unlock()

	h.cancel(nil)

	if stopped {
		return
	}

	m.executionClosed(ctx, &closed, prefix)

	if m.isStandard(closed.StateMachineArn) {
		m.emitExecutionStatus(ctx, &closed, closed.Status)
	}
}
