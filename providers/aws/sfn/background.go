package sfn

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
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

// errMockClosed is the cancel cause of runs torn down by Close; such a
// run leaves the execution record untouched.
var errMockClosed = errors.New("sfn: mock closed")

// errUnchanged ends a Mutate callback that has nothing to write.
var errUnchanged = errors.New("sfn: unchanged")

// runSet owns the mock's background interpreter goroutines.
type runSet struct {
	mu sync.Mutex
	// group is what new runs join; cancelAll replaces it.
	group *runGroup
	// live holds the unfinished runs by generation, and lastGen is the last
	// generation handed out.
	live    map[uint64]*runHandle
	lastGen uint64

	// tasks are the callback and activity tasks the live runs wait on. The
	// mock's tasksMu guards them, not mu.
	tasks liveTasks
}

// liveTasks are the open tasks by token, and the ones no worker took yet by
// activity ARN. A run closes its task when it ends, so they never outlive it.
type liveTasks struct {
	pending map[string]*pendingTask
	queued  map[string][]*pendingTask
}

// runGroup is the runs one Close stops together: every run's
// context derives from ctx, wg counts the runs, inline ones included, and
// loops owns the interpreter goroutines.
type runGroup struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	wg     sync.WaitGroup
	loops  *lifecycle.Group
}

func newRunSet() *runSet {
	return &runSet{
		group: newRunGroup(), live: map[uint64]*runHandle{},
		tasks: liveTasks{pending: map[string]*pendingTask{}, queued: map[string][]*pendingTask{}},
	}
}

func newRunGroup() *runGroup {
	ctx, cancel := context.WithCancelCause(context.Background())

	return &runGroup{ctx: ctx, cancel: cancel, loops: lifecycle.NewGroup()}
}

// runHandle is one run (generation) of one execution: its own context, cancel
// and done channel, so a stale run can never act on a newer one's record.
type runHandle struct {
	group  *runGroup
	gen    uint64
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

// newRun registers a run under the current group. The run context carries the
// caller's recursion depth but not its cancellation.
func (m *Mock) newRun(ctx context.Context) *runHandle {
	r := m.runs

	r.mu.Lock()
	defer r.mu.Unlock()

	r.group.wg.Add(1)

	r.lastGen++

	base := recursionguard.WithDepth(r.group.ctx, recursionguard.Depth(ctx))
	rc, cancel := context.WithCancelCause(base)

	h := &runHandle{group: r.group, gen: r.lastGen, ctx: rc, cancel: cancel, done: make(chan struct{})}
	r.live[h.gen] = h

	return h
}

// end marks run h finished and forgets it.
func (r *runSet) end(h *runHandle) {
	h.finish()

	r.mu.Lock()
	delete(r.live, h.gen)
	r.mu.Unlock()

	h.group.wg.Done()
}

// get returns the unfinished run gen, or nil.
func (r *runSet) get(gen uint64) *runHandle {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.live[gen]
}

// cancelAll cancels every background run and waits for the goroutines to exit.
// Canceled runs leave their execution records untouched. The set stays usable.
func (r *runSet) cancelAll() {
	r.mu.Lock()
	old := r.group
	r.group = newRunGroup()
	r.mu.Unlock()

	old.cancel(errMockClosed)
	old.wg.Wait()
	_ = old.loops.Close()
}

// Close stops every background execution and waits for their goroutines.
func (m *Mock) Close() error {
	m.runs.cancelAll()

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
		running: true, gen: h.gen, closeEmitted: true,
	}

	if !m.executions.SetIfAbsent(arn, ed) {
		h.cancel(nil)
		m.runs.end(h)

		return m.idempotentReuse(arn, name, driver.TypeStandard, in.Input, true, now)
	}

	m.emitStartedMetric(ctx, in.StateMachineArn, now)

	awaitParked(ctx, m.launch(ed, h, spec, ""))

	// The run has recorded its first event by now.
	if cur, ok := m.executions.Get(arn); ok {
		ed = cur
	}

	out := ed.exec

	return &out, nil
}

// awaitParked waits for ch with the caller's write scope parked: the run that
// closes ch changes state on its own goroutine, so the caller holds nothing
// while it waits.
func awaitParked(ctx context.Context, ch <-chan struct{}) {
	resume := snapshot.Park(ctx)
	defer resume()

	<-ch
}

// launch starts the interpreter goroutine for run h of ed (stored already,
// marked running and owned by h) and returns a channel closed once its first history
// event is recorded and its RUNNING status event published. prefix is the
// close-metric prefix ("" or redrivenPrefix).
func (m *Mock) launch(ed *execData, h *runHandle, spec *runSpec, prefix string) <-chan struct{} {
	first := make(chan struct{})
	in := spec.input
	in.Integrations = m.integrations()
	in.Now = m.now

	// h still counts in its group, so the group's loops are open.
	h.group.loops.Start(func(context.Context) {
		defer m.runs.end(h)

		// The run's own write scope, not the one of the request that started it.
		// The run parks it while it waits, and between two states.
		ctx, exit := m.opts.StateGate.EnterOwned(h.ctx, h.group.ctx.Done(), "sfn execution")
		defer exit()

		in.BetweenStates = func() { snapshot.Park(ctx)() }

		announce := m.streamHistory(context.WithoutCancel(ctx), ed, h, &in, func() { close(first) })
		defer announce()

		res := interpret(ctx, spec.definition, &in)

		announce()
		m.finishBackground(context.WithoutCancel(ctx), ed.exec.ARN, h, res, prefix)
	})

	return first
}

// streamHistory makes in's events show up in ed's history while run h goes on.
// After the first event it publishes the RUNNING status event and calls started,
// before the run enters a state, so the event precedes whatever closes the
// execution. The returned func does the same for a run that recorded no event.
func (m *Mock) streamHistory(
	ctx context.Context, ed *execData, h *runHandle, in *asl.RunInput, started func(),
) (announce func()) {
	running := ed.exec

	announce = sync.OnceFunc(func() {
		defer started()

		m.emitExecutionStatus(ctx, &running, driver.ExecStatusRunning)
	})

	in.OnEvent = func(ev driver.HistoryEvent) {
		_, _ = m.executions.Mutate(running.ARN, func(p **execData) error {
			if (*p).gen != h.gen || (*p).exec.Status != driver.ExecStatusRunning {
				return errUnchanged
			}

			(*p).exec.History = append((*p).exec.History, ev)

			return nil
		})

		announce()
	}

	return announce
}

// recordResumePoint keeps where run res ended for the next redrive. A stopped run
// that recorded none keeps the one it started from. ed is a private copy.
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
func (m *Mock) finishBackground(ctx context.Context, arn string, h *runHandle, res *asl.RunResult, prefix string) {
	var (
		stopped bool
		closed  driver.Execution
	)

	found, err := m.executions.Mutate(arn, func(p **execData) error {
		ed := *p
		if ed.gen != h.gen || errors.Is(context.Cause(h.ctx), errMockClosed) {
			return errUnchanged
		}

		stopped = ed.exec.Status != driver.ExecStatusRunning
		ed.recordResumePoint(res)

		if !stopped {
			ed.exec.Status, ed.exec.Output, ed.exec.Error, ed.exec.Cause = res.Status, res.Output, res.Error, res.Cause
			ed.exec.StopDate = m.now()
			ed.exec.History = res.History
		}

		ed.running = false
		ed.settle = settle.Window{}
		closed = ed.exec

		return nil
	})
	if !found || err != nil {
		return
	}

	h.cancel(nil)

	if stopped {
		return
	}

	m.executionClosed(ctx, &closed, prefix)

	if m.isStandard(closed.StateMachineArn) {
		m.emitExecutionStatus(ctx, &closed, closed.Status)
	}
}
