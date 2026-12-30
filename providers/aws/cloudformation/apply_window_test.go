package cloudformation

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	cfn "github.com/stackshy/cloudemu/v2/services/cloudformation"
)

// blockProv is slowProv whose Create of "slow" blocks until release closes.
type blockProv struct {
	slowProv
	started chan struct{}
	release chan struct{}
}

func newBlockProv() blockProv {
	return blockProv{slowProv: newSlowProv(), started: make(chan struct{}), release: make(chan struct{})}
}

func (p blockProv) Create(ctx context.Context, req cfn.ResourceRequest) (*cfn.ProvisionedResource, error) {
	if cfn.PropString(req.Properties, "Name") == "slow" {
		close(p.started)
		<-p.release
	}

	return p.slowProv.Create(ctx, req)
}

func newBlockMock(p blockProv, async bool) (*Mock, *config.FakeClock) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))

	opts := []config.Option{config.WithClock(fc), config.WithRegion("us-east-1"), config.WithAccountID("123456789012")}
	if async {
		opts = append(opts, config.WithAsyncSettle())
	}

	m := New(config.NewOptions(opts...))
	m.SetRegistry(cfn.Registry{"Test::Slow": p})

	return m, fc
}

// waitBlocked reports whether done stays open for a while, that is the call
// behind it is held back.
func waitBlocked(done <-chan struct{}) bool {
	select {
	case <-done:
		return false
	case <-time.After(50 * time.Millisecond):
		return true
	}
}

// A DeleteStack that arrives while an update is still applying waits for it,
// in both modes. A Snapshot does not wait and has the stack as it was before
// the update. Synchronously the delete then runs on the
// finished update. Under AsyncSettle the update is then pending, and the
// delete is refused instead of being lost.
func TestDeleteAndSnapshotDuringAnApplyingUpdate(t *testing.T) {
	for _, async := range []bool{false, true} {
		p := newBlockProv()
		m, fc := newBlockMock(p, async)
		ctx := context.Background()

		_, err := m.CreateStack(ctx, &cfn.CreateStackInput{StackName: "s", TemplateBody: slowTemplate("a")})
		requireNoError(t, err)
		fc.Advance(settled)
		m.Tick(context.Background(), fc.Now())

		updated := make(chan struct{})

		go func() {
			defer close(updated)

			_, uerr := m.UpdateStack(ctx, &cfn.UpdateStackInput{StackName: "s", TemplateBody: slowTemplate("a", "slow")})
			requireNoError(t, uerr)
		}()

		<-p.started

		var derr error

		deleted := make(chan struct{})

		go func() { defer close(deleted); derr = m.DeleteStack(ctx, &cfn.DeleteStackInput{StackName: "s"}) }()

		saved, err := snapshottest.Take(ctx, m, snapshot.Options{})
		requireNoError(t, err)

		restored, _ := newBlockMock(p, async)
		requireNoError(t, restored.Restore(ctx, saved))

		before := stackStatus(t, restored, "s")
		assertEqual(t, before.Status, cfn.StatusCreateComplete, "status in the snapshot")
		assertEqual(t, before.TemplateBody, slowTemplate("a"), "template in the snapshot")

		if !waitBlocked(deleted) {
			t.Fatalf("async=%v: the delete ran inside the update", async)
		}

		close(p.release)
		<-updated
		<-deleted

		if async {
			if derr == nil || !strings.Contains(derr.Error(), cfn.StatusUpdateInProgress) {
				t.Fatalf("async delete of an updating stack: %v", derr)
			}

			fc.Advance(settled)
			requireNoError(t, m.DeleteStack(ctx, &cfn.DeleteStackInput{StackName: "s"}))
			fc.Advance(settled)
			m.Tick(context.Background(), fc.Now())
		} else {
			requireNoError(t, derr)
		}

		assertEqual(t, strings.Join(stackStatuses(t, m, "s")[2:], ","),
			"UPDATE_IN_PROGRESS,UPDATE_COMPLETE_CLEANUP_IN_PROGRESS,UPDATE_COMPLETE,DELETE_IN_PROGRESS,DELETE_COMPLETE",
			"history")
		assertDeletedOnce(t, p.slowProv, "a", "slow")
	}
}

// Snapshot copies every slice it marshals, so it can run beside a cancel,
// which drops events in place, and a delete, which drops resource rows.
func TestSnapshotRacesWithCancelAndDelete(t *testing.T) {
	for range 10 {
		p := newSlowProv()
		m, fc := newSlowAsyncMock(p)
		ctx := context.Background()

		_, err := m.CreateStack(ctx, &cfn.CreateStackInput{StackName: "s", TemplateBody: slowTemplate("a", "b")})
		requireNoError(t, err)
		fc.Advance(settled)

		_, err = m.UpdateStack(ctx, &cfn.UpdateStackInput{StackName: "s", TemplateBody: slowTemplate("a2", "b")})
		requireNoError(t, err)

		var wg sync.WaitGroup

		wg.Add(2)

		go func() {
			defer wg.Done()

			for range 20 {
				_, _ = snapshottest.Take(ctx, m, snapshot.Options{})
			}
		}()

		go func() {
			defer wg.Done()

			_ = m.CancelUpdateStack(ctx, &cfn.CancelUpdateStackInput{StackName: "s"})
			fc.Advance(settled)
			m.Tick(context.Background(), fc.Now())
			_ = m.DeleteStack(ctx, &cfn.DeleteStackInput{StackName: "s"})
			fc.Advance(settled)
			m.Tick(context.Background(), fc.Now())
		}()

		wg.Wait()
		assertDeletedOnce(t, p, "a", "b", "a2")
	}
}
