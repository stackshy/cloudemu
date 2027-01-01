package lambda

import (
	"context"
	stderrors "errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// promptCall bounds a call that must not wait for a running invocation.
const promptCall = 5 * time.Second

// failingEngine is a blockingEngine whose Remove of the keys in fail returns an
// error, or panics when panics is set.
type failingEngine struct {
	*blockingEngine

	failMu sync.Mutex
	fail   map[string]bool
	panics bool
	failed int
}

func (e *failingEngine) Remove(ctx context.Context, name string) error {
	e.failMu.Lock()
	defer e.failMu.Unlock()

	if e.fail[name] {
		e.failed++

		if e.panics {
			panic("remove failed")
		}

		return stderrors.New("cannot remove " + name)
	}

	return e.blockingEngine.Remove(ctx, name)
}

func (e *failingEngine) failures() int {
	e.failMu.Lock()
	defer e.failMu.Unlock()

	return e.failed
}

type invokeResult struct {
	out *driver.InvokeOutput
	err error
}

// drainFixture is a function "real-fn" updated twice under AsyncSettle while an
// invocation still runs on its first deployment, which is keyed "real-fn" and
// was retired by the second update.
type drainFixture struct {
	m       *Mock
	eng     *failingEngine
	invoked chan invokeResult
	advance func()
	once    sync.Once
}

// finish lets the running invocation end and checks it ran the code it started on.
func (f *drainFixture) finish(t *testing.T) {
	t.Helper()

	f.once.Do(func() { close(f.eng.release) })

	res := <-f.invoked
	if res.err != nil {
		t.Fatalf("invocation running on the retired deployment failed: %v", res.err)
	}

	if got := string(res.out.Payload); got != "v1" {
		t.Errorf("invocation ran %q, want v1", got)
	}
}

func updateCode(t *testing.T, m *Mock, code string) {
	t.Helper()

	promptly(t, "UpdateFunctionCode "+code, func() error {
		_, err := m.UpdateFunction(context.Background(), "real-fn", driver.FunctionConfig{Code: []byte(code)})

		return err
	})
}

// promptly fails the test unless fn succeeds without waiting for the invocation.
func promptly(t *testing.T, what string, fn func() error) {
	t.Helper()

	done := make(chan error, 1)

	go func() { done <- fn() }()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	case <-time.After(promptCall):
		t.Fatalf("%s waits for a running invocation", what)
	}
}

func newDrainFixture(t *testing.T) *drainFixture {
	t.Helper()

	eng := &failingEngine{
		blockingEngine: &blockingEngine{
			codeEngine: newCodeEngine(), hold: "real-fn",
			entered: make(chan struct{}), release: make(chan struct{}),
		},
		fail: map[string]bool{},
	}
	m, fc := newEngineSettleMock(eng, true)
	f := &drainFixture{
		m: m, eng: eng, invoked: make(chan invokeResult, 1),
		advance: func() { fc.Advance(2 * time.Second) },
	}

	t.Cleanup(func() { f.once.Do(func() { close(eng.release) }) })

	cfg := engineFuncConfig()
	cfg.Code = []byte("v1")

	if _, err := m.CreateFunction(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}

	f.advance()
	updateCode(t, m, "v2")

	// The update is InProgress, so this invocation runs v1 under "real-fn".
	go func() {
		out, err := m.Invoke(context.Background(), driver.InvokeInput{FunctionName: "real-fn"})
		f.invoked <- invokeResult{out, err}
	}()

	<-eng.entered
	f.advance()

	return f
}

// waitDrained waits until no deployment is being removed.
func waitDrained(t *testing.T, m *Mock) {
	t.Helper()

	for deadline := time.Now().Add(promptCall); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		m.mu.Lock()
		n := len(m.draining)
		m.mu.Unlock()

		if n == 0 {
			return
		}
	}

	t.Fatal("deployments still draining")
}

// TestCloseEndsWaitingDrain: Close of the provider ends the removal that waits
// for a running invocation, so no drain survives a reset, and the deployment
// is not removed by the closed state.
func TestCloseEndsWaitingDrain(t *testing.T) {
	f := newDrainFixture(t)

	updateCode(t, f.m, "v3")
	f.advance()

	promptly(t, "Close", f.m.Close)

	f.finish(t)
	time.Sleep(50 * time.Millisecond)

	if keys := f.eng.keys(); !slices.Contains(keys, "real-fn") {
		t.Fatalf("a closed provider removed the deployment: %v", keys)
	}
}

// TestDrainQueueFullLeavesDeploymentRetired: a removal the full drain queue
// refuses is not lost. The deployment stays listed as retired and the next code
// update removes it.
func TestDrainQueueFullLeavesDeploymentRetired(t *testing.T) {
	f := newDrainFixture(t)

	stop := make(chan struct{})
	f.m.drains = lifecycle.NewPool(f.m.opts, "test", 1, 0)
	f.m.drains.Submit(func(context.Context) { <-stop })

	updateCode(t, f.m, "v3")
	f.advance()
	waitDrained(t, f.m)

	if fd, _ := f.m.funcs.Get("real-fn"); !slices.Contains(fd.retired, "real-fn") {
		t.Fatalf("retired keys = %v, want the deployment whose removal was refused", fd.retired)
	}

	close(stop)
	f.finish(t)
	updateCode(t, f.m, "v4")
	f.advance()
	waitDrained(t, f.m)

	if keys := f.eng.keys(); slices.Contains(keys, "real-fn") {
		t.Fatalf("deployments = %v, want the retired one removed", keys)
	}
}

// TestCodeUpdateDoesNotWaitForRunningInvocation: the update that retires a
// deployment returns while an invocation still runs on it and leaves the
// function free for the next operation; the deployment goes once the invocation
// ends.
func TestCodeUpdateDoesNotWaitForRunningInvocation(t *testing.T) {
	f := newDrainFixture(t)

	updateCode(t, f.m, "v3")
	f.advance()

	promptly(t, "UpdateFunctionConfiguration", func() error {
		_, err := f.m.UpdateFunction(context.Background(), "real-fn", driver.FunctionConfig{Timeout: 7})

		return err
	})
	f.advance()

	promptly(t, "PublishVersion", func() error {
		_, err := f.m.PublishVersion(context.Background(), "real-fn", "")

		return err
	})

	if keys := f.eng.keys(); !slices.Contains(keys, "real-fn") {
		t.Fatalf("deployment removed while an invocation runs on it: %v", keys)
	}

	f.finish(t)
	waitDrained(t, f.m)

	if keys := f.eng.keys(); slices.Contains(keys, "real-fn") {
		t.Errorf("retired deployment still deployed after its invocation ended: %v", keys)
	}
}

// TestDeleteAndRecreateWhileRetiredDeploymentDrains: a delete during the drain
// removes the live and prior deployments itself, the name is free at once, and
// the late removal of the old deployment does not touch the new function's.
func TestDeleteAndRecreateWhileRetiredDeploymentDrains(t *testing.T) {
	f := newDrainFixture(t)
	ctx := context.Background()

	updateCode(t, f.m, "v3")

	promptly(t, "DeleteFunction", func() error { return f.m.DeleteFunction(ctx, "real-fn") })

	if keys := f.eng.keys(); !slices.Equal(keys, []string{"real-fn"}) {
		t.Errorf("deployments after the delete = %v, want only the one still running", keys)
	}

	promptly(t, "CreateFunction", func() error {
		cfg := engineFuncConfig()
		cfg.Code = []byte("new")
		_, err := f.m.CreateFunction(ctx, cfg)

		return err
	})
	f.advance()

	f.finish(t)
	waitDrained(t, f.m)

	if got := invokedCode(t, f.m, ""); got != "new" {
		t.Errorf("recreated function runs %q, want new", got)
	}

	if keys := f.eng.keys(); len(keys) != 1 || keys[0] == "real-fn" {
		t.Errorf("deployments = %v, want only the recreated function's", keys)
	}

	if err := f.m.DeleteFunction(ctx, "real-fn"); err != nil {
		t.Fatal(err)
	}

	if keys := f.eng.keys(); len(keys) != 0 {
		t.Errorf("deployments left after the last delete: %v", keys)
	}
}

// TestFailedBackgroundRemovalIsRetried: a background removal that fails or
// panics has no caller, so the next code update removes the deployment.
func TestFailedBackgroundRemovalIsRetried(t *testing.T) {
	for name, panics := range map[string]bool{"error": false, "panic": true} {
		t.Run(name, func(t *testing.T) {
			f := newDrainFixture(t)
			f.eng.fail["real-fn"], f.eng.panics = true, panics

			updateCode(t, f.m, "v3")
			f.finish(t)
			waitDrained(t, f.m)

			if f.eng.failures() != 1 || !slices.Contains(f.eng.keys(), "real-fn") {
				t.Fatalf("%d failed removals, deployments %v", f.eng.failures(), f.eng.keys())
			}

			f.eng.failMu.Lock()
			f.eng.fail = nil
			f.eng.failMu.Unlock()

			f.advance()
			updateCode(t, f.m, "v4")

			if keys := f.eng.keys(); slices.Contains(keys, "real-fn") || len(keys) != 2 {
				t.Errorf("deployments = %v, want the live and prior ones", keys)
			}
		})
	}
}

// TestSnapshotListsDrainingDeployment: a snapshot taken during a drain keeps the
// key, so a process restored from it still removes the deployment.
func TestSnapshotListsDrainingDeployment(t *testing.T) {
	f := newDrainFixture(t)
	ctx := context.Background()

	updateCode(t, f.m, "v3")

	data, err := snapshottest.Take(ctx, f.m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	restored, _ := newEngineSettleMock(f.eng, true)
	if err := restored.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	if fd, _ := restored.funcs.Get("real-fn"); !slices.Contains(fd.retired, "real-fn") {
		t.Errorf("restored retired keys = %v, want the draining one listed", fd.retired)
	}

	f.finish(t)
	waitDrained(t, f.m)
}

// TestRestoreDuringDrainKeepsServedDeployment: an install that brings back a
// function serving the draining deployment closes the replaced mock, which ends
// the drain, so the deployment stays.
func TestRestoreDuringDrainKeepsServedDeployment(t *testing.T) {
	f := newDrainFixture(t)
	ctx := context.Background()

	other, _ := newEngineSettleMock(newCodeEngine(), true)

	cfg := engineFuncConfig()
	cfg.Code = []byte("v1")

	if _, err := other.CreateFunction(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	data, err := snapshottest.Take(ctx, other, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	updateCode(t, f.m, "v3")

	restored, _ := newEngineSettleMock(f.eng, true)
	if err := restored.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	if err := f.m.Close(); err != nil {
		t.Fatal(err)
	}

	f.finish(t)

	if got := invokedCode(t, restored, ""); got != "v1" {
		t.Errorf("restored function runs %q, want v1", got)
	}
}

// TestDeleteRemovesEveryDeploymentDespiteFailure: one deployment that cannot be
// removed does not leak the function's others, and the failure is reported.
func TestDeleteRemovesEveryDeploymentDespiteFailure(t *testing.T) {
	f := newDrainFixture(t)
	f.finish(t)

	f.eng.fail["real-fn"] = true

	err := f.m.DeleteFunction(context.Background(), "real-fn")
	if err == nil || !strings.Contains(err.Error(), "cannot remove real-fn") {
		t.Errorf("DeleteFunction err = %v, want the failed removal", err)
	}

	if keys := f.eng.keys(); !slices.Equal(keys, []string{"real-fn"}) {
		t.Errorf("deployments after the delete = %v, want only the failed one", keys)
	}
}

// TestAliasMissingVersionNamesFunctionARN: CreateAlias, UpdateAlias and a
// routing weight on a missing version name the version-qualified function ARN.
func TestAliasMissingVersionNamesFunctionARN(t *testing.T) {
	m, _ := newEngineSettleMock(newCodeEngine(), false)
	ctx := context.Background()

	if _, err := m.CreateFunction(ctx, engineFuncConfig()); err != nil {
		t.Fatal(err)
	}

	if _, err := m.PublishVersion(ctx, "real-fn", ""); err != nil {
		t.Fatal(err)
	}

	if _, err := m.CreateAlias(ctx, driver.AliasConfig{FunctionName: "real-fn", Name: "live", FunctionVersion: "1"}); err != nil {
		t.Fatal(err)
	}

	routing := &driver.AliasRoutingConfig{AdditionalVersionWeights: map[string]float64{"10": 0.5}}
	create := func(cfg driver.AliasConfig) error { _, err := m.CreateAlias(ctx, cfg); return err }
	update := func(cfg driver.AliasConfig) error { _, err := m.UpdateAlias(ctx, cfg); return err }

	const want = "Function not found: arn:aws:lambda:us-east-1:123456789012:function:real-fn:10"

	for name, err := range map[string]error{
		"create":         create(driver.AliasConfig{FunctionName: "real-fn", Name: "a", FunctionVersion: "10"}),
		"create routing": create(driver.AliasConfig{FunctionName: "real-fn", Name: "a", FunctionVersion: "1", RoutingConfig: routing}),
		"update":         update(driver.AliasConfig{FunctionName: "real-fn", Name: "live", FunctionVersion: "10"}),
		"update routing": update(driver.AliasConfig{FunctionName: "real-fn", Name: "live", RoutingConfig: routing}),
	} {
		if !errors.IsNotFound(err) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s err = %v, want NotFound %q", name, err, want)
		}
	}
}
