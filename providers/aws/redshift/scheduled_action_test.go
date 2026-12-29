package redshift

import (
	"context"
	"errors"
	"testing"
	"time"

	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const testRole = "arn:aws:iam::123456789012:role/scheduler"

func ptr[T any](v T) *T { return &v }

func pauseInput(expr, cluster string) rdbdriver.RedshiftScheduledActionInput {
	return rdbdriver.RedshiftScheduledActionInput{
		Schedule: ptr(expr), IAMRole: ptr(testRole), Targets: []rdbdriver.RedshiftTargetAction{{Type: rdbdriver.RedshiftTargetPauseCluster, ClusterID: cluster}},
	}
}

func TestParseSchedule(t *testing.T) {
	// 2025-01-01 is a Wednesday.
	from := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	for expr, want := range map[string]string{
		"at(2025-03-04T05:06:07)":     "2025-03-04T05:06:07",
		"cron(0 10 * * ? *)":          "2025-01-01T10:00:00",
		"cron(15 0 ? * MON-FRI *)":    "2025-01-01T00:15:00",
		"cron(0 0 L * ? *)":           "2025-01-31T00:00:00",
		"cron(0 0 LW 8 ? *)":          "2025-08-29T00:00:00",
		"cron(0 0 1W 2 ? *)":          "2025-02-03T00:00:00",
		"cron(0 0 ? * 6L *)":          "2025-01-31T00:00:00",
		"cron(0 0 ? * TUE#2 *)":       "2025-01-14T00:00:00",
		"cron(30 8/6 ? FEB SUN 2026)": "2026-02-01T08:30:00",
		"cron(0 0 29 2 ? *)":          "2028-02-29T00:00:00",
	} {
		s, err := parseSchedule(expr)
		requireNoError(t, err)

		got, ok := s.next(from)
		if !ok || got.Format(atLayout) != want {
			t.Errorf("%s: next = %s (%v), want %s", expr, got.Format(atLayout), ok, want)
		}
	}

	for _, expr := range []string{
		"", "rate(1 hour)", "at(tomorrow)", "cron(0 10 * * *)", "cron(0 10 * * * *)", "cron(0 10 ? * ? *)",
		"cron(0/30 * * * ? *)", "cron(60 1 * * ? *)", "cron(0 1 32 * ? *)", "cron(0 1 ? * MON#6 *)",
	} {
		_, err := parseSchedule(expr)
		requireFault(t, err, "InvalidSchedule")
	}
}

func TestScheduledActionRuns(t *testing.T) {
	m, fc := newAsyncMock()
	ctx := context.Background()

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1", NodeType: "ra3.xlplus", NumberOfNodes: 2})
	requireNoError(t, err)

	a, err := m.CreateScheduledAction(ctx, "stop", pauseInput("cron(0 10 * * ? *)", "c1"))
	requireNoError(t, err)
	assertEqual(t, true, a.Enabled)
	assertEqual(t, 5, len(a.NextInvocations))

	_, err = m.CreateScheduledAction(ctx, "start", rdbdriver.RedshiftScheduledActionInput{
		Schedule: ptr("cron(0 12 * * ? *)"), IAMRole: ptr(testRole),
		Targets: []rdbdriver.RedshiftTargetAction{{Type: rdbdriver.RedshiftTargetResumeCluster, ClusterID: "c1"}},
	})
	requireNoError(t, err)

	fc.Advance(9 * time.Hour)
	assertEqual(t, false, m.Tick(ctx, fc.Now()))

	fc.Advance(time.Hour)
	assertEqual(t, true, m.Tick(ctx, fc.Now()))
	assertEqual(t, "paused", clusterState(t, m, "c1"))
	// The same run is not repeated.
	assertEqual(t, false, m.Tick(ctx, fc.Now()))

	fc.Advance(2 * time.Hour)
	assertEqual(t, true, m.Tick(ctx, fc.Now()))
	assertEqual(t, "available", clusterState(t, m, "c1"))

	_, err = m.CreateScheduledAction(ctx, "grow", rdbdriver.RedshiftScheduledActionInput{
		Schedule: ptr("at(2025-01-01T13:00:00)"), IAMRole: ptr(testRole),
		Targets: []rdbdriver.RedshiftTargetAction{{Type: rdbdriver.RedshiftTargetResizeCluster, ClusterID: "c1", Resize: &rdbdriver.RedshiftResizeInput{NumberOfNodes: 4}}},
	})
	requireNoError(t, err)
	fc.Advance(time.Hour)
	m.Tick(ctx, fc.Now())

	got, err := m.DescribeClusters(ctx, []string{"c1"})
	requireNoError(t, err)
	assertEqual(t, 4, got[0].NumberOfNodes)
	assertEqual(t, "resizing", got[0].State)

	// A run that cannot work is reported as failed.
	requireNoError(t, m.DeleteCluster(ctx, "c1"))
	fc.Advance(21 * time.Hour)
	m.Tick(ctx, fc.Now())
	assertEqual(t, "3628", eventIDs(t, m, "scheduled-action", "stop"))
}

func TestScheduledActionDisabledAndModify(t *testing.T) {
	m, fc := newAsyncMock()
	ctx := context.Background()

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1"})
	requireNoError(t, err)

	in := pauseInput("cron(0 10 * * ? *)", "c1")
	in.Enable = ptr(false)

	a, err := m.CreateScheduledAction(ctx, "stop", in)
	requireNoError(t, err)
	assertEqual(t, 0, len(a.NextInvocations))

	fc.Advance(11 * time.Hour)
	assertEqual(t, false, m.Tick(ctx, fc.Now()))

	// Enabling it does not make up for the run it missed.
	_, err = m.ModifyScheduledAction(ctx, "stop", rdbdriver.RedshiftScheduledActionInput{Enable: ptr(true)})
	requireNoError(t, err)
	assertEqual(t, false, m.Tick(ctx, fc.Now()))

	list, err := m.DescribeScheduledActions(ctx, rdbdriver.RedshiftScheduledActionFilter{
		TargetType: rdbdriver.RedshiftTargetPauseCluster, Active: ptr(true), Filters: map[string][]string{"cluster-identifier": {"c1"}},
	})
	requireNoError(t, err)
	assertEqual(t, 1, len(list))
	assertEqual(t, testRole, list[0].IAMRole)

	list, err = m.DescribeScheduledActions(ctx, rdbdriver.RedshiftScheduledActionFilter{EndTime: fc.Now().Add(time.Hour)})
	requireNoError(t, err)
	assertEqual(t, 0, len(list))

	requireNoError(t, m.DeleteScheduledAction(ctx, "stop"))
	requireFault(t, m.DeleteScheduledAction(ctx, "stop"), "ScheduledActionNotFound")
	assertEqual(t, "3626 3627", eventIDs(t, m, "scheduled-action", "stop"))
}

func TestScheduledActionErrors(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1"})
	requireNoError(t, err)
	_, err = m.CreateScheduledAction(ctx, "a", pauseInput("cron(0 10 * * ? *)", "c1"))
	requireNoError(t, err)

	_, err = m.CreateScheduledAction(ctx, "a", pauseInput("cron(0 10 * * ? *)", "c1"))
	requireFault(t, err, "ScheduledActionAlreadyExists")
	_, err = m.CreateScheduledAction(ctx, "b", pauseInput("nonsense", "c1"))
	requireFault(t, err, "InvalidSchedule")
	_, err = m.CreateScheduledAction(ctx, "b", pauseInput("cron(0 10 * * ? *)", "nope"))
	assertError(t, err, true)

	in := pauseInput("cron(0 10 * * ? *)", "c1")
	in.Targets = []rdbdriver.RedshiftTargetAction{{Type: rdbdriver.RedshiftTargetResizeCluster, ClusterID: "c1"}}
	_, err = m.CreateScheduledAction(ctx, "b", in)
	requireFault(t, err, "InvalidScheduledAction")

	in.Targets = append(in.Targets, rdbdriver.RedshiftTargetAction{Type: rdbdriver.RedshiftTargetPauseCluster, ClusterID: "c1"})
	_, err = m.CreateScheduledAction(ctx, "b", in)
	assertEqual(t, true, errors.Is(err, rdbdriver.ErrInvalidParameterCombination))
	_, err = m.ModifyScheduledAction(ctx, "a", in)
	assertEqual(t, true, errors.Is(err, rdbdriver.ErrInvalidParameterCombination))

	in.Targets = nil
	_, err = m.CreateScheduledAction(ctx, "b", in)
	requireFault(t, err, "InvalidScheduledAction")

	// A rejected change leaves the action as it was.
	_, err = m.ModifyScheduledAction(ctx, "a", rdbdriver.RedshiftScheduledActionInput{Schedule: ptr("nonsense")})
	requireFault(t, err, "InvalidSchedule")

	list, err := m.DescribeScheduledActions(ctx, rdbdriver.RedshiftScheduledActionFilter{Name: "a"})
	requireNoError(t, err)
	assertEqual(t, "cron(0 10 * * ? *)", list[0].Schedule)

	_, err = m.DescribeScheduledActions(ctx, rdbdriver.RedshiftScheduledActionFilter{Name: "b"})
	requireFault(t, err, "ScheduledActionNotFound")
	_, err = m.ModifyScheduledAction(ctx, "b", rdbdriver.RedshiftScheduledActionInput{})
	requireFault(t, err, "ScheduledActionNotFound")
}
