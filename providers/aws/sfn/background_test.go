package sfn_test

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	"github.com/stackshy/cloudemu/v2/services/sfn/driver"
)

const gateDrain = 5 * time.Second

func pauseGate(t *testing.T, g *snapshot.Gate) (resume func()) {
	t.Helper()

	resume, err := g.Pause(t.Context(), gateDrain)
	if err != nil {
		t.Fatalf("Pause: %v", err)
	}

	return resume
}

// startGated starts an execution of def on a provider with a writer gate.
func startGated(t *testing.T, def func(activity string) string) (*snapshot.Gate, *awsprovider.Provider, string, string) {
	t.Helper()

	gate := snapshot.NewGate(config.RealClock{})
	p := awsprovider.New(config.WithStateGate(gate))
	t.Cleanup(func() { _ = p.SFN.Close() })

	act, _, err := p.SFN.CreateActivity(t.Context(), "gated", nil)
	if err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}

	return gate, p, act, startStandard(t, p, "gated", def(act), `{}`)
}

// TestStepWaitsForResume: a run that waits for a worker does not hold up a
// snapshot, and the answer changes the execution only after the snapshot.
func TestStepWaitsForResume(t *testing.T) {
	ctx := context.Background()
	gate, p, act, arn := startGated(t, func(activity string) string {
		return `{"StartAt":"W","States":{"W":{"Type":"Task","Resource":"` + activity + `","Next":"P"},"P":{"Type":"Pass","End":true}}}`
	})

	tok, _, err := p.SFN.GetActivityTask(ctx, act, "w")
	if err != nil || tok == "" {
		t.Fatalf("GetActivityTask = %q, %v", tok, err)
	}

	resume := pauseGate(t, gate)

	before, _ := p.SFN.DescribeExecution(ctx, arn)

	if err = p.SFN.SendTaskSuccess(ctx, tok, `{"ok":1}`); err != nil {
		t.Fatalf("SendTaskSuccess: %v", err)
	}

	time.Sleep(100 * time.Millisecond)

	if got, _ := p.SFN.DescribeExecution(ctx, arn); got.Status != driver.ExecStatusRunning || len(got.History) != len(before.History) {
		t.Fatalf("the run went on during the pause: %s with %d events, had %d", got.Status, len(got.History), len(before.History))
	}

	resume()
	awaitExec(t, p, arn, driver.ExecStatusSucceeded)
}

// TestSyncChildDoesNotHoldGate: a parent that waits for its child is parked,
// and both close after the pause.
func TestSyncChildDoesNotHoldGate(t *testing.T) {
	ctx := context.Background()
	gate, p, act, child := startGated(t, func(activity string) string {
		return `{"StartAt":"W","States":{"W":{"Type":"Task","Resource":"` + activity + `","End":true}}}`
	})

	c, err := p.SFN.DescribeExecution(ctx, child)
	if err != nil {
		t.Fatalf("DescribeExecution: %v", err)
	}

	parent := startStandard(t, p, "parent", `{"StartAt":"C","States":{"C":{"Type":"Task",`+
		`"Resource":"arn:aws:states:::states:startExecution.sync:2","Parameters":{"StateMachineArn":"`+c.StateMachineArn+`","Input":{}},`+
		`"TimeoutSeconds":30,"End":true}}}`, `{}`)

	resume := pauseGate(t, gate)
	resume()

	for range 2 { // the child started first and the parent's own
		tok, _, err := p.SFN.GetActivityTask(ctx, act, "w")
		if err != nil || tok == "" {
			t.Fatalf("GetActivityTask = %q, %v", tok, err)
		}

		if err = p.SFN.SendTaskSuccess(ctx, tok, `{"ok":1}`); err != nil {
			t.Fatalf("SendTaskSuccess: %v", err)
		}
	}

	awaitExec(t, p, parent, driver.ExecStatusSucceeded)

	if w := gate.Writers(); len(w) != 0 {
		t.Fatalf("scopes left after the runs: %+v", w)
	}
}

// TestCloseDuringPause: an install closes the replaced provider while the
// writers are paused; a run that has an answer to record must not block it.
func TestCloseDuringPause(t *testing.T) {
	ctx := context.Background()
	gate, p, act, _ := startGated(t, func(activity string) string {
		return `{"StartAt":"W","States":{"W":{"Type":"Task","Resource":"` + activity + `","End":true}}}`
	})

	tok, _, err := p.SFN.GetActivityTask(ctx, act, "w")
	if err != nil || tok == "" {
		t.Fatalf("GetActivityTask = %q, %v", tok, err)
	}

	defer pauseGate(t, gate)()

	if err = p.SFN.SendTaskSuccess(ctx, tok, `{}`); err != nil {
		t.Fatalf("SendTaskSuccess: %v", err)
	}

	gate.Retire()

	closed := make(chan error, 1)

	go func() { closed <- p.SFN.Close() }()

	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(gateDrain):
		t.Fatal("Close waits for the end of the pause")
	}
}
