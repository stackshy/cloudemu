package eventbridgescheduler_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/eventbridgescheduler"
)

func TestSnapshotRestore(t *testing.T) {
	ctx := context.Background()
	src := newMock()

	g, err := src.CreateScheduleGroup(ctx, "g1", map[string]string{"a": "1"})
	requireNoError(t, err)

	sched, err := src.CreateSchedule(ctx, scheduleInput("s1", "g1"))
	requireNoError(t, err)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	requireNoError(t, err)

	dst := eventbridgescheduler.New(config.NewOptions())
	requireNoError(t, dst.Restore(ctx, data))

	gotSched, err := dst.GetSchedule(ctx, "g1", "s1")
	requireNoError(t, err)

	if gotSched.Arn != sched.Arn || string(gotSched.Target) != string(sched.Target) {
		t.Fatalf("restored schedule does not match original identity")
	}

	gotGroup, err := dst.GetScheduleGroup(ctx, "g1")
	requireNoError(t, err)

	if gotGroup.Arn != g.Arn || gotGroup.Tags["a"] != "1" {
		t.Fatalf("restored group does not match original identity")
	}
}

func TestSnapshotEmpty(t *testing.T) {
	ctx := context.Background()

	data, err := snapshottest.Take(ctx, newMock(), snapshot.Options{})
	requireNoError(t, err)

	if err := eventbridgescheduler.New(config.NewOptions()).Restore(ctx, data); err != nil {
		t.Fatalf("restore empty snapshot: %v", err)
	}
}

// TestSnapshotKeepsUnsetStartDate proves a schedule without a start or end date
// still has none after a restore, instead of the JSON value null.
func TestSnapshotKeepsUnsetStartDate(t *testing.T) {
	ctx := context.Background()
	src := newMock()

	want, err := src.CreateSchedule(ctx, scheduleInput("s1", ""))
	requireNoError(t, err)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	dst := newMock()
	requireNoError(t, dst.Restore(ctx, data))

	got, err := dst.GetSchedule(ctx, "", "s1")
	requireNoError(t, err)

	if got.StartDate != nil || got.EndDate != nil {
		t.Fatalf("restored dates = %q, %q, want none", got.StartDate, got.EndDate)
	}

	if string(got.Target) != string(want.Target) || string(got.FlexibleTimeWindow) != string(want.FlexibleTimeWindow) {
		t.Fatalf("restored target = %s, window = %s", got.Target, got.FlexibleTimeWindow)
	}
}
