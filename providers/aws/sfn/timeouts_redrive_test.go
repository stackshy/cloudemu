package sfn_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/sfn"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/sfn/driver"
)

// A Lambda Task that outlives TimeoutSeconds fails with States.Timeout.
func TestLambdaTaskTimeout(t *testing.T) {
	m := taskMock(t, fakeLambda{fn: func(ctx context.Context, _ string, _ []byte) ([]byte, string, error) {
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
		}

		return []byte(`{}`), "", nil
	}})

	def := `{"StartAt":"T","States":{"T":{"Type":"Task","Resource":"` + lambdaFuncARN + `","TimeoutSeconds":1,"End":true}}}`

	start := time.Now()
	exec := runSync(t, m, "lambda-timeout", def, `{}`)

	if exec.Status != driver.ExecStatusFailed || exec.Error != "States.Timeout" {
		t.Fatalf("execution = %s/%s, want FAILED States.Timeout", exec.Status, exec.Error)
	}

	if time.Since(start) > 5*time.Second {
		t.Fatalf("timeout took %s", time.Since(start))
	}
}

// TimeoutSecondsPath is resolved from the state input; the timeout is catchable.
func TestLambdaTaskTimeoutPathCatch(t *testing.T) {
	m := taskMock(t, fakeLambda{fn: func(ctx context.Context, _ string, _ []byte) ([]byte, string, error) {
		<-ctx.Done()

		return nil, "", nil
	}})

	def := `{"StartAt":"T","States":{"T":{"Type":"Task","Resource":"` + lambdaFuncARN + `","TimeoutSecondsPath":"$.t",
		"Catch":[{"ErrorEquals":["States.Timeout"],"Next":"Done","ResultPath":"$.err"}],"End":true},"Done":{"Type":"Succeed"}}}`

	exec := runSync(t, m, "lambda-timeout-path", def, `{"t":1}`)
	requireOK(t, exec)

	if e, _ := outputMap(t, exec)["err"].(map[string]any); e["Error"] != "States.Timeout" {
		t.Fatalf("caught = %v", e)
	}
}

// A timed-out Task is retried like any other failure.
func TestLambdaTaskTimeoutRetried(t *testing.T) {
	var calls atomic.Int32

	m := taskMock(t, fakeLambda{fn: func(ctx context.Context, _ string, _ []byte) ([]byte, string, error) {
		if calls.Add(1) == 1 {
			<-ctx.Done()

			return nil, "", nil
		}

		return []byte(`{"ok":true}`), "", nil
	}})

	def := `{"StartAt":"T","States":{"T":{"Type":"Task","Resource":"` + lambdaFuncARN + `","TimeoutSeconds":1,
		"Retry":[{"ErrorEquals":["States.Timeout"],"MaxAttempts":1,"IntervalSeconds":1}],"End":true}}}`

	exec := runSync(t, m, "lambda-timeout-retry", def, `{}`)
	requireOK(t, exec)

	if calls.Load() != 2 {
		t.Fatalf("lambda called %d times, want 2", calls.Load())
	}
}

// The activity heartbeat clock starts at worker pickup, not at scheduling.
func TestActivityHeartbeatStartsAtPickup(t *testing.T) {
	p := newAWS(t)
	ctx := context.Background()

	actArn, _, _ := p.SFN.CreateActivity(ctx, "hb", nil)
	def := `{"StartAt":"W","States":{"W":{"Type":"Task","HeartbeatSeconds":1,"Resource":"` + actArn + `","End":true}}}`
	arn := startStandard(t, p, "act-hb", def, `{}`)

	// Unpicked for longer than HeartbeatSeconds: still RUNNING.
	time.Sleep(1500 * time.Millisecond)

	if got, _ := p.SFN.DescribeExecution(ctx, arn); got.Status != driver.ExecStatusRunning {
		t.Fatalf("status before pickup = %s, want RUNNING", got.Status)
	}

	if tok, _, _ := p.SFN.GetActivityTask(ctx, actArn, "w"); tok == "" {
		t.Fatal("no task to pick up")
	}

	// Picked up and silent: the heartbeat window now expires.
	if exec := awaitExec(t, p, arn, driver.ExecStatusFailed); exec.Error != "States.Timeout" {
		t.Fatalf("error = %q, want States.Timeout", exec.Error)
	}
}

// TimeoutSeconds on an activity is schedule-to-close: it expires unpicked.
func TestActivityTimeoutCoversScheduleToClose(t *testing.T) {
	p := newAWS(t)
	actArn, _, _ := p.SFN.CreateActivity(context.Background(), "s2c", nil)
	def := `{"StartAt":"W","States":{"W":{"Type":"Task","TimeoutSeconds":1,"Resource":"` + actArn + `","End":true}}}`

	if exec := awaitExec(t, p, startStandard(t, p, "act-s2c", def, `{}`), driver.ExecStatusFailed); exec.Error != "States.Timeout" {
		t.Fatalf("error = %q, want States.Timeout", exec.Error)
	}
}

func TestSQSSendMessageReturnsMD5OfMessageAttributes(t *testing.T) {
	p := newAWS(t)
	q := newQueue(t, p, "attrs")

	def := `{"StartAt":"S","States":{"S":{"Type":"Task","Resource":"arn:aws:states:::sqs:sendMessage",
		"Parameters":{"QueueUrl":"` + q.URL + `","MessageBody":"b",
		"MessageAttributes":{"k":{"DataType":"String","StringValue":"v"}}},"End":true}}}`

	exec := runExpress(t, p, "sqs-attrs", def, `{}`)
	requireOK(t, exec)

	want := mqdriver.MD5OfMessageAttributes(map[string]mqdriver.MessageAttributeValue{"k": {DataType: "String", StringValue: "v"}})
	if got := outputMap(t, exec)["MD5OfMessageAttributes"]; got != want || want == "" {
		t.Fatalf("MD5OfMessageAttributes = %v, want %q", got, want)
	}
}

// failOnce builds a Lambda that fails the call numbered failAt exactly once and
// records which payloads it saw.
func failOnce(failAt int32, seen *[]string, calls *atomic.Int32) fakeLambda {
	return fakeLambda{fn: func(_ context.Context, _ string, payload []byte) ([]byte, string, error) {
		n := calls.Add(1)
		*seen = append(*seen, string(payload))

		if n == failAt {
			return nil, "boom", nil
		}

		return payload, "", nil
	}}
}

func TestRedriveMapRerunsOnlyUnsuccessfulIterations(t *testing.T) {
	var (
		calls atomic.Int32
		seen  []string
	)

	m := taskMock(t, failOnce(2, &seen, &calls))

	def := `{"StartAt":"M","States":{"M":{"Type":"Map","ItemsPath":"$.items","ItemProcessor":{"StartAt":"T","States":{"T":{
		"Type":"Task","Resource":"` + lambdaFuncARN + `","End":true}}},"End":true}}}`

	exec := startInput(t, m, "redrive-map", def, `{"items":[1,2,3]}`)
	if exec.Status != driver.ExecStatusFailed {
		t.Fatalf("first run = %s, want FAILED", exec.Status)
	}

	seen = nil

	if _, err := m.RedriveExecution(context.Background(), exec.ARN); err != nil {
		t.Fatalf("RedriveExecution: %v", err)
	}

	got, _ := m.DescribeExecution(context.Background(), exec.ARN)
	if got.Status != driver.ExecStatusSucceeded || !jsonEqual(t, got.Output, `[1,2,3]`) {
		t.Fatalf("redriven = %s %s (%s)", got.Status, got.Output, got.Cause)
	}

	// Iteration 1 succeeded before the failure and is not re-run.
	if len(seen) != 2 || seen[0] != "2" || seen[1] != "3" {
		t.Fatalf("redrive ran iterations %v, want only [2 3]", seen)
	}
}

func TestRedriveParallelRerunsOnlyFailedBranches(t *testing.T) {
	var (
		calls atomic.Int32
		seen  []string
	)

	m := taskMock(t, failOnce(2, &seen, &calls))

	branch := func(n string) string {
		return `{"StartAt":"T` + n + `","States":{"T` + n + `":{"Type":"Task","Resource":"` + lambdaFuncARN + `","End":true}}}`
	}
	def := `{"StartAt":"P","States":{"P":{"Type":"Parallel","Branches":[` + branch("a") + `,` + branch("b") + `,` + branch("c") + `],"End":true}}}`

	failedArn := startIn(t, m, "redrive-par", driver.TypeStandard, def).ARN

	if got, _ := m.DescribeExecution(context.Background(), failedArn); got.Status != driver.ExecStatusFailed {
		t.Fatalf("first run = %s, want FAILED", got.Status)
	}

	seen = nil

	if _, err := m.RedriveExecution(context.Background(), failedArn); err != nil {
		t.Fatalf("RedriveExecution: %v", err)
	}

	got, _ := m.DescribeExecution(context.Background(), failedArn)
	if got.Status != driver.ExecStatusSucceeded {
		t.Fatalf("redriven = %s (%s)", got.Status, got.Cause)
	}

	var out []any
	if err := json.Unmarshal([]byte(got.Output), &out); err != nil || len(out) != 3 {
		t.Fatalf("output = %s", got.Output)
	}

	// Branch a succeeded before b failed: only b and c are re-run.
	if len(seen) != 2 {
		t.Fatalf("redrive ran %d branches, want 2 (b and c)", len(seen))
	}
}

const oneTask = `{"StartAt":"T","States":{"T":{"Type":"Task","Resource":"` + lambdaFuncARN + `","End":true}}}`

// update replaces the definition of the state machine exec ran on.
func update(t *testing.T, m *sfn.Mock, exec *driver.Execution, def string) {
	t.Helper()

	if _, err := m.UpdateStateMachine(context.Background(), driver.UpdateStateMachineInput{
		ARN: exec.StateMachineArn, Definition: def,
	}); err != nil {
		t.Fatalf("UpdateStateMachine: %v", err)
	}
}

// A redrive runs the definition the execution started with, also when an update
// removed the failed state, and also after a snapshot restore.
func TestRedriveUsesOriginalDefinition(t *testing.T) {
	for _, restored := range []bool{false, true} {
		var (
			calls atomic.Int32
			seen  []string
		)

		ctx := context.Background()
		m := taskMock(t, failOnce(1, &seen, &calls))
		exec := startInput(t, m, "redrive-def", oneTask, `{"n":1}`)
		update(t, m, exec, `{"StartAt":"Renamed","States":{"Renamed":{"Type":"Pass","Result":"new","End":true}}}`)

		if restored {
			raw, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
			if err != nil {
				t.Fatal(err)
			}

			m = taskMock(t, failOnce(0, &seen, &calls))
			if err := m.Restore(ctx, raw); err != nil {
				t.Fatal(err)
			}
		}

		if _, err := m.RedriveExecution(ctx, exec.ARN); err != nil {
			t.Fatalf("RedriveExecution: %v", err)
		}

		got, _ := m.DescribeExecution(ctx, exec.ARN)
		if got.Status != driver.ExecStatusSucceeded || !jsonEqual(t, got.Output, `{"n":1}`) || calls.Load() != 2 {
			t.Fatalf("restored=%v: redriven = %s %s (%s), %d Lambda calls", restored, got.Status, got.Output, got.Cause, calls.Load())
		}
	}
}

// A snapshot from before executions kept their definition redrives with the
// current one. When that no longer has the failed state, the run fails.
func TestRedriveOldSnapshotWithoutFailedState(t *testing.T) {
	ctx := context.Background()
	m := taskMock(t, fakeLambda{fn: func(context.Context, string, []byte) ([]byte, string, error) { return nil, "boom", nil }})
	exec := startInput(t, m, "redrive-old", oneTask, `{}`)
	update(t, m, exec, `{"StartAt":"Renamed","States":{"Renamed":{"Type":"Pass","End":true}}}`)

	raw, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatal(err)
	}

	var snap map[string]map[string]map[string]any
	if err = json.Unmarshal(raw.State, &snap); err != nil {
		t.Fatal(err)
	}

	delete(snap["executions"][exec.ARN], "Definition")

	if raw.State, err = json.Marshal(snap); err != nil {
		t.Fatal(err)
	}

	if err = m.Restore(ctx, raw); err != nil {
		t.Fatal(err)
	}

	if _, err = m.RedriveExecution(ctx, exec.ARN); err != nil {
		t.Fatalf("RedriveExecution: %v", err)
	}

	got, _ := m.DescribeExecution(ctx, exec.ARN)
	if got.Status != driver.ExecStatusFailed || got.Error != "States.Runtime" {
		t.Fatalf("redriven = %s %s (%s), want FAILED States.Runtime", got.Status, got.Error, got.Cause)
	}
}

// A Lambda function a redriven execution runs can read, redrive and stop that
// same execution.
func TestRedriveLambdaCallsBack(t *testing.T) {
	ctx := context.Background()

	for _, stop := range []bool{false, true} {
		var (
			m     *sfn.Mock
			calls atomic.Int32
			arn   string
		)

		m = taskMock(t, fakeLambda{fn: func(context.Context, string, []byte) ([]byte, string, error) {
			if calls.Add(1) == 1 {
				return nil, "boom", nil
			}

			if got, err := m.DescribeExecution(ctx, arn); err != nil || got.Status != driver.ExecStatusRunning || !got.StopDate.IsZero() {
				t.Errorf("describe from Lambda = %+v, %v, want RUNNING", got, err)
			}

			if _, err := m.RedriveExecution(ctx, arn); err == nil {
				t.Error("redrive of a running execution succeeded")
			}

			if stop {
				if _, err := m.StopExecution(ctx, arn, "Halt", "from lambda"); err != nil {
					t.Errorf("StopExecution: %v", err)
				}
			}

			return []byte(`{"ok":1}`), "", nil
		}})

		arn = startInput(t, m, "call-back", oneTask, `{}`).ARN
		done := make(chan error, 1)

		go func() {
			_, err := m.RedriveExecution(ctx, arn)
			done <- err
		}()

		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("RedriveExecution: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("redrive deadlocked on a Lambda that reads the execution")
		}

		want, wantErr := driver.ExecStatusSucceeded, ""
		if stop {
			want, wantErr = driver.ExecStatusAborted, "Halt"
		}

		if got, _ := m.DescribeExecution(ctx, arn); got.Status != want || got.Error != wantErr {
			t.Fatalf("stop=%v: final = %s %q, want %s %q", stop, got.Status, got.Error, want, wantErr)
		}
	}
}

// A panic while a definition runs fails that execution; it does not stop the
// process, whether the run is inline or on a goroutine.
func TestInterpreterPanicFailsExecution(t *testing.T) {
	ctx := context.Background()
	m := taskMock(t, fakeLambda{fn: func(context.Context, string, []byte) ([]byte, string, error) { panic("kaboom") }})
	actArn, _, _ := m.CreateActivity(ctx, "parks", nil)

	for name, next := range map[string]string{
		"inline":     `{"Type":"Pass","End":true}`,
		"background": `{"Type":"Task","Resource":"` + actArn + `","End":true}`,
	} {
		def := `{"StartAt":"T","States":{"T":{"Type":"Task","Resource":"` + lambdaFuncARN + `","Next":"N"},"N":` + next + `}}`
		arn := startInput(t, m, name, def, `{}`).ARN

		var got *driver.Execution
		for range 100 {
			if got, _ = m.DescribeExecution(ctx, arn); got.Status != driver.ExecStatusRunning {
				break
			}

			time.Sleep(10 * time.Millisecond)
		}

		if got.Status != driver.ExecStatusFailed || got.Error != "States.Runtime" {
			t.Fatalf("%s: %s %s, want FAILED States.Runtime", name, got.Status, got.Error)
		}

		if n := len(got.History); n < 3 || got.History[0].Type != "ExecutionStarted" || got.History[n-1].Type != "ExecutionFailed" {
			t.Fatalf("%s: history = %+v", name, got.History)
		}
	}
}

// statusRecorder is an EventBridge seam that keeps the published statuses.
type statusRecorder struct {
	mu       sync.Mutex
	statuses []string
}

func (r *statusRecorder) PublishServiceEvent(_ context.Context, _, _ string, detail any, _ []string) {
	raw, _ := json.Marshal(detail)

	var d struct {
		Status string `json:"status"`
	}

	_ = json.Unmarshal(raw, &d)

	r.mu.Lock()
	defer r.mu.Unlock()

	r.statuses = append(r.statuses, d.Status)
}

func (r *statusRecorder) all() string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return strings.Join(r.statuses, " ")
}

// awaitStatus polls until the execution has the wanted status.
func awaitStatus(t *testing.T, m *sfn.Mock, arn, want string) *driver.Execution {
	t.Helper()

	var got *driver.Execution

	for range 300 {
		if got, _ = m.DescribeExecution(context.Background(), arn); got.Status == want {
			return got
		}

		time.Sleep(10 * time.Millisecond)
	}

	t.Fatalf("status = %s %s (%s), want %s", got.Status, got.Error, got.Cause, want)

	return nil
}

func historyTypes(t *testing.T, m *sfn.Mock, arn string) string {
	t.Helper()

	events, err := m.GetExecutionHistory(context.Background(), arn, false)
	if err != nil {
		t.Fatal(err)
	}

	types := make([]string, len(events))

	for i := range events {
		types[i] = events[i].Type

		if events[i].ID != int64(i+1) || (i > 0 && events[i].Timestamp.Before(events[i-1].Timestamp)) {
			t.Errorf("event %d out of order: %+v", i, events[i])
		}
	}

	return strings.Join(types, " ")
}

// Stopping an execution from the Lambda function of its state B keeps the
// history of that run, publishes the events in order, and leaves B as the
// resume point: the next redrive does not run A again.
func TestStopDuringRunKeepsHistoryAndResumePoint(t *testing.T) {
	const (
		fnA   = "arn:aws:lambda:us-east-1:000000000000:function:a"
		fnB   = "arn:aws:lambda:us-east-1:000000000000:function:b"
		runB  = " TaskStateEntered LambdaFunctionScheduled LambdaFunctionStarted"
		first = "ExecutionStarted" + runB + " LambdaFunctionSucceeded TaskStateExited" + runB
		again = " LambdaFunctionFailed ExecutionFailed ExecutionRedriven" + runB + " ExecutionAborted"
	)

	for _, tc := range []struct {
		name            string
		parks, redriven bool // has an activity after B; stopped in a redrive
		tail            string
		history, events string
	}{
		{"inline redrive", false, true, `"End":true}`, first + again, "RUNNING FAILED RUNNING ABORTED"},
		{"inline redrive, state after B", false, true, `"Next":"C"},"C":{"Type":"Pass","End":true}`, first + again, "RUNNING FAILED RUNNING ABORTED"},
		{"parked redrive", true, true, "", first + again, "RUNNING FAILED RUNNING ABORTED"},
		{"parked first run", true, false, "", first + " ExecutionAborted", "RUNNING ABORTED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var (
				m              *sfn.Mock
				callsA, callsB atomic.Int32
			)

			ctx := context.Background()
			arn := make(chan string, 1)

			m = taskMock(t, fakeLambda{fn: func(_ context.Context, fn string, in []byte) ([]byte, string, error) {
				if fn == fnA {
					callsA.Add(1)
					return in, "", nil
				}

				n := callsB.Add(1)
				if tc.redriven && n == 1 {
					return nil, "boom", nil
				}

				if n == 1 || (tc.redriven && n == 2) {
					if _, err := m.StopExecution(ctx, <-arn, "Halt", "from lambda"); err != nil {
						t.Errorf("StopExecution: %v", err)
					}
				}

				return in, "", nil
			}})

			rec := &statusRecorder{}
			m.SetEventPublisher(rec)

			tail, final := tc.tail, driver.ExecStatusSucceeded
			if tc.parks {
				act, _, _ := m.CreateActivity(ctx, "parks", nil)
				tail, final = `"Next":"C"},"C":{"Type":"Task","Resource":"`+act+`","End":true}`, driver.ExecStatusRunning
			}

			exec := startInput(t, m, "stop", `{"StartAt":"A","States":{"A":{"Type":"Task","Resource":"`+fnA+
				`","Next":"B"},"B":{"Type":"Task","Resource":"`+fnB+`",`+tail+`}}`, `{}`)

			if tc.redriven {
				awaitStatus(t, m, exec.ARN, driver.ExecStatusFailed)
			}

			arn <- exec.ARN

			if tc.redriven {
				if _, err := m.RedriveExecution(ctx, exec.ARN); err != nil {
					t.Fatalf("RedriveExecution: %v", err)
				}
			}

			if got := awaitStatus(t, m, exec.ARN, driver.ExecStatusAborted); got.Error != "Halt" {
				t.Errorf("error = %q, want Halt", got.Error)
			}

			if got := historyTypes(t, m, exec.ARN); got != tc.history {
				t.Errorf("history =\n%s\nwant\n%s", got, tc.history)
			}

			time.Sleep(20 * time.Millisecond) // the ABORTED event follows the status

			if got := rec.all(); got != tc.events {
				t.Errorf("events = %s, want %s", got, tc.events)
			}

			before := callsB.Load()

			if _, err := m.RedriveExecution(ctx, exec.ARN); err != nil {
				t.Fatalf("second RedriveExecution: %v", err)
			}

			for range 300 {
				if callsB.Load() > before {
					break
				}

				time.Sleep(10 * time.Millisecond)
			}

			awaitStatus(t, m, exec.ARN, final)

			if a, b := callsA.Load(), callsB.Load(); a != 1 || b != before+1 {
				t.Errorf("A ran %d times and B %d, want 1 and %d", a, b, before+1)
			}
		})
	}
}

// A panic in a state with a timeout runs on its own goroutine. It fails the
// execution like any other, and a redrive resumes at that state.
func TestPanicFailsExecutionAtItsState(t *testing.T) {
	for _, timeout := range []string{"", `"TimeoutSeconds":5,`} {
		var calls atomic.Int32

		ctx := context.Background()
		m := taskMock(t, fakeLambda{fn: func(_ context.Context, _ string, in []byte) ([]byte, string, error) {
			if calls.Add(1) == 2 {
				panic("kaboom")
			}

			return in, "", nil
		}})

		exec := startInput(t, m, "panic", `{"StartAt":"A","States":{"A":{"Type":"Task","Resource":"`+lambdaFuncARN+
			`","Next":"B"},"B":{"Type":"Task",`+timeout+`"Resource":"`+lambdaFuncARN+`","End":true}}}`, `{}`)

		got := awaitStatus(t, m, exec.ARN, driver.ExecStatusFailed)
		if got.Error != "States.Runtime" || !strings.Contains(got.Cause, "kaboom") {
			t.Fatalf("timeout %q: %s (%s), want States.Runtime with the panic", timeout, got.Error, got.Cause)
		}

		if _, err := m.RedriveExecution(ctx, exec.ARN); err != nil {
			t.Fatalf("RedriveExecution: %v", err)
		}

		awaitStatus(t, m, exec.ARN, driver.ExecStatusSucceeded)

		if n := calls.Load(); n != 3 {
			t.Errorf("timeout %q: %d Lambda calls, want 3 (A, B, B)", timeout, n)
		}
	}
}

// startInput creates a STANDARD machine and starts one execution with input.
func startInput(t *testing.T, m *sfn.Mock, name, def, input string) *driver.Execution {
	t.Helper()

	ctx := context.Background()

	arn, _, _, err := m.CreateStateMachine(ctx, driver.CreateStateMachineInput{
		Name: name, Definition: def, RoleArn: "arn:aws:iam::000000000000:role/r", Type: driver.TypeStandard,
	})
	if err != nil {
		t.Fatalf("CreateStateMachine: %v", err)
	}

	exec, err := m.StartExecution(ctx, driver.StartExecutionInput{StateMachineArn: arn, Name: name + "-run", Input: input})
	if err != nil {
		t.Fatalf("StartExecution: %v", err)
	}

	return exec
}
