package resourcemanager

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// purger records the projects it was asked to purge, after failing once.
type purger struct {
	projects []string
	fail     error
}

func (p *purger) Purge(_ context.Context, s scope.Scope) error {
	if err := p.fail; err != nil {
		p.fail = nil
		return err
	}

	p.projects = append(p.projects, s.Project)

	return nil
}

// TestProjectPurgedAfterRetention: a deleted project keeps its resources for 30
// days and loses them on the first tick after that, once. A failed purge is
// tried again.
func TestProjectPurgedAfterRetention(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc))
	m := New(opts, operations.New(opts.Clock, operations.Limits{}))
	ctx := t.Context()

	kept := &purger{}
	m.AddPurger(kept)

	for _, id := range []string{"gone-proj", "live-proj", "back-proj"} {
		if _, err := m.CreateProject(ctx, &driver.CreateProjectInput{ID: id}); err != nil {
			t.Fatal(err)
		}
	}

	for _, id := range []string{"gone-proj", "back-proj"} {
		if _, err := m.DeleteProject(ctx, id); err != nil {
			t.Fatal(err)
		}
	}

	fc.Advance(29 * 24 * time.Hour)

	if m.Tick(ctx, fc.Now()) || len(kept.projects) != 0 {
		t.Fatalf("purged %v before the retention was over", kept.projects)
	}

	if _, err := m.UndeleteProject(ctx, "back-proj"); err != nil {
		t.Fatal(err)
	}

	fc.Advance(2 * 24 * time.Hour)

	kept.fail = errors.New("busy")

	for range 3 {
		m.Tick(ctx, fc.Now())
	}

	if len(kept.projects) != 1 || kept.projects[0] != "gone-proj" {
		t.Fatalf("purged %v, want gone-proj once", kept.projects)
	}

	if _, err := m.GetProject(ctx, "gone-proj"); cerrors.ReasonOf(err) != driver.ReasonProjectNotFound {
		t.Errorf("get a purged project = %v", err)
	}

	if _, err := m.CreateProject(ctx, &driver.CreateProjectInput{ID: "gone-proj"}); !cerrors.IsAlreadyExists(err) {
		t.Errorf("create with the id of a purged project = %v, want AlreadyExists", err)
	}
}
