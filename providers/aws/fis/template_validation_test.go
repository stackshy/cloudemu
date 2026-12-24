package fis_test

import (
	"context"
	"reflect"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/fis/driver"
)

func actionOn(target string, startAfter ...string) driver.Action {
	return driver.Action{
		ActionID:   "aws:ec2:stop-instances",
		Targets:    map[string]string{"Instances": target},
		StartAfter: startAfter,
	}
}

func instanceTargets(names ...string) map[string]driver.Target {
	out := make(map[string]driver.Target, len(names))
	for _, n := range names {
		out[n] = driver.Target{ResourceType: "aws:ec2:instance", SelectionMode: "ALL"}
	}

	return out
}

func TestCreateTemplateReferencesAndStopConditionSource(t *testing.T) {
	alarm := driver.StopCondition{
		Source: "aws:cloudwatch:alarm", Value: "arn:aws:cloudwatch:us-east-1:123456789012:alarm:a",
	}
	none := driver.StopCondition{Source: "none"}
	wait := driver.Action{ActionID: "aws:fis:wait"}

	cases := []struct {
		name    string
		actions map[string]driver.Action
		targets map[string]driver.Target
		stops   []driver.StopCondition
		ok      bool
	}{
		{"target shared by two actions", map[string]driver.Action{"a": actionOn("x"), "b": actionOn("x", "a")},
			instanceTargets("x"), []driver.StopCondition{none}, true},
		{"action without targets", map[string]driver.Action{"a": wait}, nil, []driver.StopCondition{none}, true},
		{"unused target", map[string]driver.Action{"a": wait}, instanceTargets("x"), []driver.StopCondition{none}, true},
		{"alarm source", map[string]driver.Action{"a": wait}, nil, []driver.StopCondition{alarm}, true},
		{"undefined target", map[string]driver.Action{"a": actionOn("x"), "b": actionOn("y")},
			instanceTargets("x"), []driver.StopCondition{none}, false},
		{"target name in another case", map[string]driver.Action{"a": actionOn("X")},
			instanceTargets("x"), []driver.StopCondition{none}, false},
		{"no targets defined", map[string]driver.Action{"a": actionOn("x")}, nil, []driver.StopCondition{none}, false},
		{"undefined startAfter", map[string]driver.Action{"a": actionOn("x", "x")},
			instanceTargets("x"), []driver.StopCondition{none}, false},
		{"unknown source", map[string]driver.Action{"a": wait}, nil, []driver.StopCondition{{Source: "bogus"}}, false},
		{"missing source", map[string]driver.Action{"a": wait}, nil, []driver.StopCondition{{}}, false},
		{"unknown second source", map[string]driver.Action{"a": wait}, nil,
			[]driver.StopCondition{alarm, {Source: "bogus"}}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newMock()
			in := sampleCreateInput()
			in.Actions, in.Targets, in.StopConditions = tc.actions, tc.targets, tc.stops

			_, err := m.CreateExperimentTemplate(context.Background(), in)
			stored, _, listErr := m.ListExperimentTemplates(context.Background(), driver.Page{})
			requireNoError(t, listErr)

			if tc.ok {
				requireNoError(t, err)

				return
			}

			if !cerrors.IsInvalidArgument(err) {
				t.Fatalf("err = %v, want InvalidArgument", err)
			}

			if len(stored) != 0 {
				t.Fatalf("refused create stored %d templates", len(stored))
			}
		})
	}
}

func TestUpdateTemplateJudgesMergedTemplate(t *testing.T) {
	desc := "changed"
	actions := func(a map[string]driver.Action) *map[string]driver.Action { return &a }
	targets := func(names ...string) *map[string]driver.Target {
		out := instanceTargets(names...)

		return &out
	}

	cases := []struct {
		name string
		in   driver.UpdateExperimentTemplateInput
		ok   bool
	}{
		{"new action on stored target", driver.UpdateExperimentTemplateInput{
			Actions: actions(map[string]driver.Action{"b": actionOn("targetInstances")})}, true},
		{"new targets keep the used one", driver.UpdateExperimentTemplateInput{
			Targets: targets("targetInstances", "more")}, true},
		{"actions and targets together", driver.UpdateExperimentTemplateInput{
			Actions: actions(map[string]driver.Action{"b": actionOn("y")}), Targets: targets("y")}, true},
		{"alarm source", driver.UpdateExperimentTemplateInput{
			StopConditions: &[]driver.StopCondition{{Source: "aws:cloudwatch:alarm", Value: "arn:aws:cloudwatch:us-east-1:123456789012:alarm:a"}}}, true},
		{"new action on undefined target", driver.UpdateExperimentTemplateInput{Description: &desc,
			Actions: actions(map[string]driver.Action{"b": actionOn("y")})}, false},
		{"new targets drop the used one", driver.UpdateExperimentTemplateInput{Description: &desc,
			Targets: targets("y")}, false},
		{"targets emptied", driver.UpdateExperimentTemplateInput{Description: &desc, Targets: targets()}, false},
		{"startAfter names a replaced action", driver.UpdateExperimentTemplateInput{Description: &desc,
			Actions: actions(map[string]driver.Action{"b": actionOn("targetInstances", "inject")})}, false},
		{"unknown source", driver.UpdateExperimentTemplateInput{Description: &desc,
			StopConditions: &[]driver.StopCondition{{Source: "bogus"}}}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			m := newMock()
			before := mustTemplate(t, m)
			in := tc.in
			in.ID = before.ID

			_, err := m.UpdateExperimentTemplate(ctx, &in)
			if tc.ok {
				requireNoError(t, err)

				return
			}

			if !cerrors.IsInvalidArgument(err) {
				t.Fatalf("err = %v, want InvalidArgument", err)
			}

			after, err := m.GetExperimentTemplate(ctx, before.ID)
			requireNoError(t, err)

			if !reflect.DeepEqual(before, after) {
				t.Fatalf("refused update changed the template:\n%+v\n%+v", before, after)
			}
		})
	}
}

// A template saved before these checks existed stays editable and startable.
func TestRestoredTemplateWithUndefinedTarget(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	requireNoError(t, m.Restore(ctx, []byte(`{"templates":{"EXTold":{"ID":"EXTold","RoleArn":"r",
		"Actions":{"a":{"actionId":"aws:ec2:stop-instances","targets":{"Instances":"gone"},"startAfter":["gone"]}},
		"StopConditions":[{"source":"bogus"}]}}}`)))

	desc := "changed"
	got, err := m.UpdateExperimentTemplate(ctx, &driver.UpdateExperimentTemplateInput{ID: "EXTold", Description: &desc})
	requireNoError(t, err)

	if got.Description != desc {
		t.Fatalf("description = %q, want %q", got.Description, desc)
	}

	targets := instanceTargets("gone")
	_, err = m.UpdateExperimentTemplate(ctx, &driver.UpdateExperimentTemplateInput{ID: "EXTold", Targets: &targets})
	requireNoError(t, err)

	_, err = m.StartExperiment(ctx, &driver.StartExperimentInput{ExperimentTemplateID: "EXTold"})
	requireNoError(t, err)
}
