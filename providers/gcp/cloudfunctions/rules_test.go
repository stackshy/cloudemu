package cloudfunctions

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

func TestCreateFunctionRequiresRuntime(t *testing.T) {
	m := New(config.NewOptions())

	_, err := m.CreateFunction(context.Background(), driver.FunctionConfig{Name: "no-runtime"})
	assert.True(t, cerrors.IsInvalidArgument(err), "got %v", err)

	_, err = m.GetFunction(context.Background(), "no-runtime")
	assert.True(t, cerrors.IsNotFound(err), "a rejected create must store nothing, got %v", err)
}

func TestValidateGen1Trigger(t *testing.T) {
	event := &EventTrigger{EventType: "google.pubsub.topic.publish", Resource: "projects/p/topics/t"}

	for name, tc := range map[string]struct {
		in      Gen1Trigger
		wantErr bool
	}{
		"https":             {in: Gen1Trigger{HTTPS: true}},
		"event":             {in: Gen1Trigger{Event: event}},
		"storage event":     {in: Gen1Trigger{Event: &EventTrigger{EventType: "google.storage.object.finalize", Resource: "projects/_/buckets/b"}}},
		"none":              {in: Gen1Trigger{}, wantErr: true},
		"both":              {in: Gen1Trigger{HTTPS: true, Event: event}, wantErr: true},
		"no eventType":      {in: Gen1Trigger{Event: &EventTrigger{Resource: "r"}}, wantErr: true},
		"no resource":       {in: Gen1Trigger{Event: &EventTrigger{EventType: "e"}}, wantErr: true},
		"bogus eventType":   {in: Gen1Trigger{Event: &EventTrigger{EventType: "bogus", Resource: "zzz"}}, wantErr: true},
		"mismatched pubsub": {in: Gen1Trigger{Event: &EventTrigger{EventType: "google.pubsub.topic.publish", Resource: "projects/_/buckets/b"}}, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			err := ValidateGen1Trigger(tc.in)
			assert.Equal(t, tc.wantErr, cerrors.IsInvalidArgument(err), "got %v", err)
		})
	}

	assert.Error(t, ValidateGen2EventTrigger(Gen2EventTrigger{}))
	assert.Error(t, ValidateGen2EventTrigger(Gen2EventTrigger{EventType: "bogus", PubsubTopic: "zz"}))
	assert.Error(t, ValidateGen2EventTrigger(Gen2EventTrigger{EventType: "google.cloud.storage.object.v1.finalized"}))
	assert.NoError(t, ValidateGen2EventTrigger(Gen2EventTrigger{
		EventType:   "google.cloud.pubsub.topic.v1.messagePublished",
		PubsubTopic: "projects/p/topics/t",
	}))
	assert.NoError(t, ValidateGen2EventTrigger(Gen2EventTrigger{
		EventType:    "google.cloud.storage.object.v1.finalized",
		EventFilters: []EventFilter{{Attribute: "bucket", Value: "b"}},
	}))
}

func TestRuntimesStageFollowsClock(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clock)))

	stages := map[string]string{}
	for _, r := range m.Runtimes() {
		stages[r.Environment+"/"+r.Name] = r.Stage
	}

	require.Equal(t, "GA", stages["GEN_2/nodejs22"])
	require.Equal(t, "GA", stages["GEN_1/nodejs22"])
	require.Equal(t, "DEPRECATED", stages["GEN_2/nodejs20"])
	require.Equal(t, "DECOMMISSIONED", stages["GEN_2/nodejs18"])
	require.NotContains(t, stages, "GEN_1/nodejs24", "nodejs24 is 2nd gen only")

	clock.Set(time.Date(2027, 11, 1, 0, 0, 0, 0, time.UTC))

	for _, r := range m.Runtimes() {
		if r.Name == "nodejs22" {
			assert.Equal(t, "DECOMMISSIONED", r.Stage)
		}
	}
}

func TestValidateRuntimeForEnv(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clock)))

	for name, tc := range map[string]struct {
		runtime string
		env     string
		wantErr bool
	}{
		"gen1 ga":             {runtime: "nodejs22", env: EnvironmentGen1},
		"gen2 ga":             {runtime: "nodejs22", env: EnvironmentGen2},
		"gen1 deprecated ok":  {runtime: "nodejs20", env: EnvironmentGen1},
		"gen2 deprecated ok":  {runtime: "nodejs20", env: EnvironmentGen2},
		"gen2 only on gen2":   {runtime: "nodejs24", env: EnvironmentGen2},
		"gen2 only on gen1":   {runtime: "nodejs24", env: EnvironmentGen1, wantErr: true},
		"empty":               {runtime: "", env: EnvironmentGen1, wantErr: true},
		"unknown":             {runtime: "cobol99", env: EnvironmentGen1, wantErr: true},
		"unknown gen2":        {runtime: "cobol99", env: EnvironmentGen2, wantErr: true},
		"decommissioned gen1": {runtime: "nodejs18", env: EnvironmentGen1, wantErr: true},
		"decommissioned gen2": {runtime: "nodejs18", env: EnvironmentGen2, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			err := m.ValidateRuntimeForEnv("function.runtime", tc.runtime, tc.env)
			assert.Equal(t, tc.wantErr, cerrors.IsInvalidArgument(err), "got %v", err)
		})
	}

	clock.Set(time.Date(2027, 11, 1, 0, 0, 0, 0, time.UTC))
	assert.True(t, cerrors.IsInvalidArgument(m.ValidateRuntimeForEnv("function.runtime", "nodejs22", EnvironmentGen2)))
}
