package sfn

import (
	"context"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/settle"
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

// startBackground registers a RUNNING execution and runs its interpreter on a
// goroutine, so StartExecution returns immediately while the run parks on its
// callback/activity/.sync wait. The execution's history streams in live.
func (m *Mock) startBackground(
	ctx context.Context, in *driver.StartExecutionInput, spec *runSpec, arn, name string, now time.Time,
) (*driver.Execution, error) {
	ed := &execData{
		exec: driver.Execution{
			ARN: arn, Name: name, StateMachineArn: in.StateMachineArn, Status: driver.ExecStatusRunning,
			Input: in.Input, StartDate: now,
		},
		running: true, done: make(chan struct{}), closeEmitted: true,
	}

	if !m.executions.SetIfAbsent(arn, ed) {
		return m.idempotentReuse(arn, name, driver.TypeStandard, in.Input, true, now)
	}

	m.emitStartedMetric(ctx, in.StateMachineArn, now)

	first := m.launch(ctx, ed, spec, "")

	m.emitExecutionStarted(ctx, snapshotExec(ed), false)

	<-first

	return snapshotExec(ed), nil
}

func snapshotExec(ed *execData) *driver.Execution {
	ed.mu.RLock()
	defer ed.mu.RUnlock()

	out := ed.exec

	return &out
}

// launch starts the interpreter goroutine for ed (already marked running with a
// done channel) and returns a channel closed once its first history event is
// recorded. prefix is the close-metric prefix ("" or redrivenPrefix).
func (m *Mock) launch(ctx context.Context, ed *execData, spec *runSpec, prefix string) <-chan struct{} {
	detached := context.WithoutCancel(ctx)
	runCtx, cancel := context.WithCancel(detached)

	ed.mu.Lock()
	ed.cancel = cancel
	ed.mu.Unlock()

	var once sync.Once

	first := make(chan struct{})
	in := spec.input
	in.Integrations = m.integrations()
	in.Now = m.now
	in.OnEvent = func(ev driver.HistoryEvent) {
		ed.mu.Lock()
		if ed.exec.Status == driver.ExecStatusRunning {
			ed.exec.History = append(ed.exec.History, ev)
		}
		ed.mu.Unlock()
		once.Do(func() { close(first) })
	}

	go func() {
		defer once.Do(func() { close(first) })

		res := interpret(runCtx, spec.definition, &in)
		m.finishBackground(detached, ed, res, prefix)
	}()

	return first
}

// finishBackground records the interpreter's outcome unless the execution was
// stopped meanwhile (in which case only the resume point is kept), then
// publishes the close side effects and releases waiters.
func (m *Mock) finishBackground(ctx context.Context, ed *execData, res *asl.RunResult, prefix string) {
	ed.mu.Lock()

	stopped := ed.exec.Status != driver.ExecStatusRunning
	ed.exec.FailedState, ed.exec.FailedStateInput, ed.exec.FailedStatePartial = res.FailedState, res.FailedInput, res.FailedPartial

	if !stopped {
		ed.exec.Status, ed.exec.Output, ed.exec.Error, ed.exec.Cause = res.Status, res.Output, res.Error, res.Cause
		ed.exec.StopDate = m.now()
		ed.exec.History = res.History
	}

	ed.running = false
	ed.settle = settle.Window{}
	done, cancel := ed.done, ed.cancel
	closed := ed.exec

	ed.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	if done != nil {
		close(done)
	}

	if stopped {
		return
	}

	m.executionClosed(ctx, &closed, prefix)

	if m.isStandard(closed.StateMachineArn) {
		m.emitExecutionStatus(ctx, &closed, closed.Status)
	}
}
