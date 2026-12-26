package sfn_test

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/sfn/driver"
)

// Stop then redrive of a parked execution, many times: each run owns its own
// generation, so a late-finishing old run cannot overwrite the redriven one or
// double-close its channel (run with -race).
func TestStopRedriveLoopIsSafe(t *testing.T) {
	p := newAWS(t)
	ctx := context.Background()

	actArn, _, _ := p.SFN.CreateActivity(ctx, "stress", nil)
	def := `{"StartAt":"W","States":{"W":{"Type":"Task","Resource":"` + actArn + `","End":true}}}`
	arn := startStandard(t, p, "stress", def, `{"n":1}`)

	const rounds = 300

	for i := 1; i <= rounds; i++ {
		if _, err := p.SFN.StopExecution(ctx, arn, "Halt", "loop"); err != nil {
			t.Fatalf("round %d StopExecution: %v", i, err)
		}

		if _, err := p.SFN.RedriveExecution(ctx, arn); err != nil {
			t.Fatalf("round %d RedriveExecution: %v", i, err)
		}

		got, _ := p.SFN.DescribeExecution(ctx, arn)
		if got.Status != driver.ExecStatusRunning || int(got.RedriveCount) != i {
			t.Fatalf("round %d: status=%s redriveCount=%d, want RUNNING/%d", i, got.Status, got.RedriveCount, i)
		}
	}

	// The surviving run is the last redrive's: a worker completes it.
	tok, in, err := p.SFN.GetActivityTask(ctx, actArn, "w")
	if err != nil || tok == "" || in != `{"n":1}` {
		t.Fatalf("GetActivityTask = %q %q %v", tok, in, err)
	}

	if err = p.SFN.SendTaskSuccess(ctx, tok, `{"ok":1}`); err != nil {
		t.Fatalf("SendTaskSuccess: %v", err)
	}

	done := awaitExec(t, p, arn, driver.ExecStatusSucceeded)
	if done.RedriveCount != rounds || done.Output != `{"ok":1}` || done.Error != "" {
		t.Fatalf("final = %+v", done)
	}
}

func settledGoroutines(base int) int {
	n := runtime.NumGoroutine()

	for deadline := time.Now().Add(3 * time.Second); n > base && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		n = runtime.NumGoroutine()
	}

	return n
}

// Close cancels parked runs, drains their goroutines, and leaves the records
// untouched.
func TestCloseCancelsParkedRuns(t *testing.T) {
	base := runtime.NumGoroutine()
	p := newAWS(t)
	ctx := context.Background()

	actArn, _, _ := p.SFN.CreateActivity(ctx, "closing", nil)
	def := `{"StartAt":"W","States":{"W":{"Type":"Task","Resource":"` + actArn + `","End":true}}}`

	var arns []string

	for i := 0; i < 5; i++ {
		sm := createMachine(t, p, "close"+string(rune('a'+i)), driver.TypeStandard, def)

		exec, err := p.SFN.StartExecution(ctx, driver.StartExecutionInput{StateMachineArn: sm, Name: "r"})
		if err != nil {
			t.Fatalf("StartExecution: %v", err)
		}

		arns = append(arns, exec.ARN)
	}

	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	for _, a := range arns {
		got, _ := p.SFN.DescribeExecution(ctx, a)
		if got.Status != driver.ExecStatusRunning || got.Error != "" || !got.StopDate.IsZero() {
			t.Fatalf("after Close %s = %+v, want untouched RUNNING", a, got)
		}
	}

	if n := settledGoroutines(base + 2); n > base+2 {
		t.Fatalf("goroutines = %d, want back to ~%d", n, base)
	}
}

// A run that was parked when the state was saved comes back ABORTED, and the
// Close of the replaced provider stops the run itself.
func TestRestoredParkedRunIsAborted(t *testing.T) {
	p := newAWS(t)
	ctx := context.Background()

	actArn, _, _ := p.SFN.CreateActivity(ctx, "restoring", nil)
	def := `{"StartAt":"W","States":{"W":{"Type":"Task","Resource":"` + actArn + `","End":true}}}`
	arn := startStandard(t, p, "restore", def, `{}`)

	snap, err := snapshottest.Take(ctx, p.SFN, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	base := runtime.NumGoroutine()

	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if n := settledGoroutines(base - 1); n >= base {
		t.Fatalf("goroutines after Close = %d, want below %d (the parked run stopped)", n, base)
	}

	restored := newAWS(t)
	if err = restored.SFN.Restore(ctx, snap); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	got, _ := restored.SFN.DescribeExecution(ctx, arn)
	if got.Status != driver.ExecStatusAborted {
		t.Fatalf("restored in-flight execution = %s, want ABORTED", got.Status)
	}
}

// A .sync parent that is stopped, or whose Task times out, aborts its child.
func TestSyncChildAbortedWithParent(t *testing.T) {
	p := newAWS(t)
	ctx := context.Background()

	actArn, _, _ := p.SFN.CreateActivity(ctx, "childwork", nil)
	child := createMachine(t, p, "slow-child", driver.TypeStandard,
		`{"StartAt":"W","States":{"W":{"Type":"Task","Resource":"`+actArn+`","End":true}}}`)

	parentDef := func(timeout string) string {
		return `{"StartAt":"Run","States":{"Run":{"Type":"Task","Resource":"arn:aws:states:::states:startExecution.sync",` +
			timeout + `"Parameters":{"StateMachineArn":"` + child + `"},"End":true}}}`
	}

	childStatus := func() string {
		execs, _ := p.SFN.ListExecutions(ctx, child, "")
		if len(execs) == 0 {
			return ""
		}

		return execs[0].Status
	}

	waitChild := func(want string) {
		t.Helper()

		for d := time.Now().Add(3 * time.Second); time.Now().Before(d); time.Sleep(10 * time.Millisecond) {
			if childStatus() == want {
				return
			}
		}

		t.Fatalf("child status = %q, want %s", childStatus(), want)
	}

	// Parent stopped.
	arn := startStandard(t, p, "parent-stop", parentDef(""), `{}`)
	waitChild(driver.ExecStatusRunning)

	if _, err := p.SFN.StopExecution(ctx, arn, "Halt", "stop parent"); err != nil {
		t.Fatalf("StopExecution: %v", err)
	}

	waitChild(driver.ExecStatusAborted)

	// Parent Task times out (a new child execution is the newest).
	arn2 := startStandard(t, p, "parent-timeout", parentDef(`"TimeoutSeconds":1,`), `{}`)
	if exec := awaitExec(t, p, arn2, driver.ExecStatusFailed); exec.Error != "States.Timeout" {
		t.Fatalf("parent error = %q, want States.Timeout", exec.Error)
	}

	waitChild(driver.ExecStatusAborted)
}

// Redrive of a RUNNING execution is rejected at once (no wait for a run exit).
func TestRedriveRunningRejectsWithoutWaiting(t *testing.T) {
	p := newAWS(t)
	ctx := context.Background()

	actArn, _, _ := p.SFN.CreateActivity(ctx, "busy", nil)
	arn := startStandard(t, p, "busy", `{"StartAt":"W","States":{"W":{"Type":"Task","Resource":"`+actArn+`","End":true}}}`, `{}`)

	start := time.Now()
	_, err := p.SFN.RedriveExecution(ctx, arn)

	if !isException(err, driver.ExExecutionNotRedrivable) || time.Since(start) > 100*time.Millisecond {
		t.Fatalf("redrive of RUNNING = %v after %s, want a fast ExecutionNotRedrivable", err, time.Since(start))
	}
}

// If the stopped run's goroutine is stuck (a Lambda ignoring ctx), the redrive is
// refused retryably instead of resuming from a stale point, and works once the
// old run exits.
func TestRedriveWhileOldRunStuck(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	p := newAWS(t)
	p.SFN.SetLambdaSyncInvoker(fakeLambda{fn: func(_ context.Context, _ string, _ []byte) ([]byte, string, error) {
		select {
		case entered <- struct{}{}:
		default:
		}

		<-release

		return []byte(`{}`), "", nil
	}})

	ctx := context.Background()
	actArn, _, _ := p.SFN.CreateActivity(ctx, "stuck", nil)
	def := `{"StartAt":"L","States":{"L":{"Type":"Task","Resource":"` + lambdaFuncARN + `","Next":"W"},
		"W":{"Type":"Task","Resource":"` + actArn + `","End":true}}}`
	arn := startStandard(t, p, "stuck", def, `{}`)

	// Stop only once the run is inside the Lambda. A run stopped earlier exits
	// without calling it, and nothing is stuck.
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the run never called the Lambda")
	}

	if _, err := p.SFN.StopExecution(ctx, arn, "Halt", "stop"); err != nil {
		t.Fatalf("StopExecution: %v", err)
	}

	if _, err := p.SFN.RedriveExecution(ctx, arn); !isException(err, driver.ExExecutionNotRedrivable) {
		t.Fatalf("redrive with the old run still unwinding = %v, want ExecutionNotRedrivable", err)
	}

	close(release)

	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		_, err := p.SFN.RedriveExecution(ctx, arn)
		if err == nil {
			break
		}

		if time.Now().After(deadline) {
			t.Fatalf("redrive never succeeded: %v", err)
		}
	}

	_ = p.Close()
}

// Close cancelling a .sync parent leaves the child's record alone.
func TestCloseDoesNotStopSyncChild(t *testing.T) {
	p := newAWS(t)
	ctx := context.Background()

	actArn, _, _ := p.SFN.CreateActivity(ctx, "kid", nil)
	child := createMachine(t, p, "kid", driver.TypeStandard,
		`{"StartAt":"W","States":{"W":{"Type":"Task","Resource":"`+actArn+`","End":true}}}`)
	parent := `{"StartAt":"R","States":{"R":{"Type":"Task","Resource":"arn:aws:states:::states:startExecution.sync",
		"Parameters":{"StateMachineArn":"` + child + `"},"End":true}}}`
	startStandard(t, p, "kid-parent", parent, `{}`)

	for d := time.Now().Add(3 * time.Second); time.Now().Before(d); time.Sleep(10 * time.Millisecond) {
		if execs, _ := p.SFN.ListExecutions(ctx, child, ""); len(execs) == 1 {
			break
		}
	}

	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	execs, _ := p.SFN.ListExecutions(ctx, child, "")
	if len(execs) != 1 || execs[0].Status != driver.ExecStatusRunning {
		t.Fatalf("child after owner Close = %+v, want untouched RUNNING", execs)
	}
}

// Restore accepts the earlier closed-token ledger shape (token -> execution ARN).
func TestRestoreAcceptsLegacyClosedTokenLedger(t *testing.T) {
	p := newAWS(t)
	ctx := context.Background()
	token := "AQCEAAAAKgAAAAMAAAAAAAAAAelegacy"

	legacy := `{"tasks":{"` + token + `":"arn:aws:states:us-east-1:000000000000:execution:sm:e"}}`
	if err := p.SFN.Restore(ctx, snapshot.Segment{State: []byte(legacy)}); err != nil {
		t.Fatalf("Restore of legacy snapshot: %v", err)
	}

	if err := p.SFN.SendTaskSuccess(ctx, token, `{}`); !isException(err, driver.ExTaskTimedOut) {
		t.Fatalf("answering a legacy closed token = %v, want TaskTimedOut", err)
	}
}
