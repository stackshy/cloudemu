package cloudformation

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	cfn "github.com/stackshy/cloudemu/v2/services/cloudformation"
)

type tickKey struct{}

// ctxProv records whether the ctx of each Delete came from the tick.
type ctxProv struct {
	mu       *sync.Mutex
	fromTick *[]bool
}

func (ctxProv) Create(_ context.Context, req cfn.ResourceRequest) (*cfn.ProvisionedResource, error) {
	return &cfn.ProvisionedResource{PhysicalID: cfn.PropString(req.Properties, "Name")}, nil
}

func (p ctxProv) Delete(ctx context.Context, _ string, _ map[string]any) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	*p.fromTick = append(*p.fromTick, ctx.Value(tickKey{}) != nil)

	return nil
}

func (ctxProv) RequiresReplacement(string) bool { return false }

// The last phase of a stack operation runs on the tick's ctx, so the calls it
// makes to other services carry the tick's write scope.
func TestSettleUsesTickContext(t *testing.T) {
	var fromTick []bool

	p := ctxProv{mu: &sync.Mutex{}, fromTick: &fromTick}
	m, fc := newSlowAsyncMock(newSlowProv())
	m.SetRegistry(cfn.Registry{"Test::Slow": p})

	ctx := context.Background()

	_, err := m.CreateStack(ctx, &cfn.CreateStackInput{StackName: "s", TemplateBody: slowTemplate("a")})
	requireNoError(t, err)
	fc.Advance(settled)
	m.Tick(ctx, fc.Now())

	requireNoError(t, m.DeleteStack(ctx, &cfn.DeleteStackInput{StackName: "s"}))
	fc.Advance(settled)

	if !m.Tick(context.WithValue(ctx, tickKey{}, true), fc.Now()) {
		t.Fatal("Tick finished nothing, want the stack delete")
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if len(fromTick) != 1 || !fromTick[0] {
		t.Fatalf("deletes from the tick ctx = %v, want [true]", fromTick)
	}
}

// stuckProv holds the next Delete of a resource halfway, like a database the
// engine takes long to stop.
type stuckProv struct {
	slowProv
	entered, release chan struct{}
}

func (p stuckProv) Delete(ctx context.Context, physicalID string, props map[string]any) error {
	close(p.entered)
	<-p.release

	return p.slowProv.Delete(ctx, physicalID, props)
}

// within runs fn and fails with "blocked" when it does not return in time.
func within(what string, fn func() error) error {
	done := make(chan error, 1)
	go func() { done <- fn() }()

	select {
	case err := <-done:
		return err
	case <-time.After(2 * time.Second):
		return fmt.Errorf("%s is blocked by the running phase", what)
	}
}

// TestSnapshotDuringSettle: while the last phase of a delete waits for a slow
// engine, snapshots and reads answer at once. The snapshot has the stack as it
// was before the phase, so a restore runs the phase again and finishes it.
func TestSnapshotDuringSettle(t *testing.T) {
	ctx := context.Background()
	p := stuckProv{slowProv: newSlowProv(), entered: make(chan struct{}), release: make(chan struct{})}
	m, fc := newSlowAsyncMock(p.slowProv)
	m.SetRegistry(cfn.Registry{"Test::Slow": p})

	_, err := m.CreateStack(ctx, &cfn.CreateStackInput{StackName: "s", TemplateBody: slowTemplate("a")})
	requireNoError(t, err)
	fc.Advance(settled)
	m.Tick(ctx, fc.Now())
	requireNoError(t, m.DeleteStack(ctx, &cfn.DeleteStackInput{StackName: "s"}))
	fc.Advance(settled)

	ticked := make(chan struct{})

	go func() {
		defer close(ticked)

		m.Tick(ctx, fc.Now())
	}()

	<-p.entered

	gap := &servetest.Gap{Issues: []string{"B3"}, Symptom: "blocked"}

	servetest.Expect(t, gap, "snapshot during a settling phase", func() error {
		var saved snapshot.Segment

		snapErr := within("Snapshot", func() (err error) {
			saved, err = snapshottest.Take(ctx, m, snapshot.Options{})

			return err
		})

		readErr := within("DescribeStacks", func() error {
			stacks, err := m.DescribeStacks(ctx, "s")
			if err != nil || stacks[0].Status != cfn.StatusDeleteInProgress {
				return fmt.Errorf("DescribeStacks during the delete = %+v, %w", stacks, err)
			}

			return nil
		})
		if err := errors.Join(snapErr, readErr); err != nil {
			return err
		}

		restored, clock := newSlowAsyncMock(p.slowProv)
		requireNoError(t, restored.Restore(ctx, saved))
		clock.Set(fc.Now())

		if !restored.Tick(ctx, clock.Now()) {
			return errors.New("the restored stack has no phase to finish")
		}

		if _, err := restored.DescribeStacks(ctx, "s"); err == nil {
			return errors.New("the restored delete did not finish")
		}

		return nil
	})

	close(p.release)
	<-ticked
}
