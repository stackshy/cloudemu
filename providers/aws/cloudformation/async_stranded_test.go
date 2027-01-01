package cloudformation

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	cfn "github.com/stackshy/cloudemu/v2/services/cloudformation"
)

// panicProv wraps slowProv with a Delete that panics while armed.
type panicProv struct {
	slowProv
	armed *atomic.Bool
}

func (p panicProv) Delete(ctx context.Context, physicalID string, props map[string]any) error {
	if p.armed.Load() {
		panic("provisioner blew up")
	}

	return p.slowProv.Delete(ctx, physicalID, props)
}

// An *_IN_PROGRESS status with nothing pending does not block a delete: the
// gate looks at the running operation, not the status.
func TestInProgressStatusWithoutOperationDoesNotBlockDelete(t *testing.T) {
	ctx := context.Background()
	p := newSlowProv()
	m, fc := newSlowAsyncMock(p)

	_, err := m.CreateStack(ctx, &cfn.CreateStackInput{StackName: "s", TemplateBody: slowTemplate("a")})
	requireNoError(t, err)
	fc.Advance(settled)
	m.Tick(context.Background(), fc.Now())

	m.ref(m.mustData(t, "s")).edit(func(cur *stackData) {
		cur.stack.Status = cfn.StatusUpdateCompleteCleanupInProgress
	})

	requireNoError(t, m.DeleteStack(ctx, &cfn.DeleteStackInput{StackName: "s"}))
}

// stuckCreate holds the Create of the resource b halfway.
type stuckCreate struct {
	slowProv
	entered, release chan struct{}
}

func (p stuckCreate) Create(ctx context.Context, req cfn.ResourceRequest) (*cfn.ProvisionedResource, error) {
	if cfn.PropString(req.Properties, "Name") == "b" {
		close(p.entered)
		<-p.release
	}

	return p.slowProv.Create(ctx, req)
}

// A snapshot taken while a stack is created has the stack as a failed create
// with the resources made so far, not in a status nothing will finish.
func TestSnapshotDuringCreate(t *testing.T) {
	ctx := context.Background()
	p := stuckCreate{slowProv: newSlowProv(), entered: make(chan struct{}), release: make(chan struct{})}
	m, _ := newSlowAsyncMock(p.slowProv)
	m.SetRegistry(cfn.Registry{"Test::Slow": p})

	created := make(chan error, 1)

	go func() {
		_, err := m.CreateStack(ctx, &cfn.CreateStackInput{StackName: "s", TemplateBody: slowTemplate("a", "b")})
		created <- err
	}()

	<-p.entered

	saved, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored, fc := newSlowAsyncMock(p.slowProv)
	requireNoError(t, restored.Restore(ctx, saved))
	assertEqual(t, stackStatus(t, restored, "s").Status, cfn.StatusCreateFailed, "status after the restore")

	requireNoError(t, restored.DeleteStack(ctx, &cfn.DeleteStackInput{StackName: "s"}))
	fc.Advance(settled)
	restored.Tick(ctx, fc.Now())
	assertDeletedOnce(t, p.slowProv, "a")

	close(p.release)
	requireNoError(t, <-created)
}

// A provisioner that panics while a phase settles fails the stack instead
// of crashing the ticker and leaving it in progress forever.
func TestPanicWhileSettlingFailsTheStack(t *testing.T) {
	ctx := context.Background()
	p := panicProv{slowProv: newSlowProv(), armed: &atomic.Bool{}}
	m, fc := newSlowAsyncMock(p.slowProv)
	m.registry["Test::Slow"] = p

	_, err := m.CreateStack(ctx, &cfn.CreateStackInput{StackName: "s", TemplateBody: slowTemplate("a")})
	requireNoError(t, err)
	fc.Advance(settled)

	_, err = m.UpdateStack(ctx, &cfn.UpdateStackInput{StackName: "s", TemplateBody: slowTemplate("a2")})
	requireNoError(t, err)

	p.armed.Store(true)
	fc.Advance(settled)

	if !m.Tick(context.Background(), fc.Now()) {
		t.Fatal("Tick should run the cleanup phase")
	}

	st := stackStatus(t, m, "s")
	assertEqual(t, st.Status, cfn.StatusUpdateComplete, "status after the panic")

	if !strings.HasPrefix(st.StatusReason, reasonInternalFailure) {
		t.Fatalf("reason = %q", st.StatusReason)
	}

	// The old "a" the interrupted cleanup did not delete is still tracked.
	// The next update and the delete leave nothing behind.
	p.armed.Store(false)

	_, err = m.UpdateStack(ctx, &cfn.UpdateStackInput{StackName: "s", TemplateBody: slowTemplate("a3")})
	requireNoError(t, err)
	fc.Advance(settled)
	m.Tick(context.Background(), fc.Now())
	assertEqual(t, stackStatus(t, m, "s").Status, cfn.StatusUpdateComplete, "next update")

	requireNoError(t, m.DeleteStack(ctx, &cfn.DeleteStackInput{StackName: "s"}))
	fc.Advance(settled)
	m.Tick(context.Background(), fc.Now())

	if live, _ := p.state(); len(live) != 0 {
		t.Fatalf("resources orphaned after the delete: %v", live)
	}
}

func TestStrandedOutcomes(t *testing.T) {
	cases := map[string]string{
		cfn.StatusCreateInProgress:                        cfn.StatusCreateFailed,
		cfn.StatusRollbackInProgress:                      cfn.StatusRollbackFailed,
		cfn.StatusUpdateInProgress:                        cfn.StatusUpdateRollbackFailed,
		cfn.StatusUpdateRollbackInProgress:                cfn.StatusUpdateRollbackFailed,
		cfn.StatusUpdateCompleteCleanupInProgress:         cfn.StatusUpdateComplete,
		cfn.StatusUpdateRollbackCompleteCleanupInProgress: cfn.StatusUpdateRollbackComplete,
		cfn.StatusDeleteInProgress:                        cfn.StatusDeleteFailed,
	}

	for from, want := range cases {
		got, ok := strandedOutcome(from)
		assertEqual(t, ok, true, from)
		assertEqual(t, got, want, from)
	}

	if _, ok := strandedOutcome(cfn.StatusReviewInProgress); ok {
		t.Fatal("REVIEW_IN_PROGRESS is a resting status")
	}
}
