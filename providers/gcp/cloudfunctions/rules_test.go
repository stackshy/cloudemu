package cloudfunctions

import (
	"context"
	"strings"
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
		"storage delete":    {in: Gen1Trigger{Event: &EventTrigger{EventType: "google.storage.object.delete", Resource: "projects/p/buckets/b"}}},
		"storage archive":   {in: Gen1Trigger{Event: &EventTrigger{EventType: "google.storage.object.archive", Resource: "projects/_/buckets/b"}}},
		"storage meta":      {in: Gen1Trigger{Event: &EventTrigger{EventType: "google.storage.object.metadataUpdate", Resource: "projects/_/buckets/b"}}},
		"storage legacy":    {in: Gen1Trigger{Event: &EventTrigger{EventType: "providers/cloud.storage/eventTypes/object.change", Resource: "projects/_/buckets/b"}}},
		"pubsub legacy":     {in: Gen1Trigger{Event: &EventTrigger{EventType: "providers/cloud.pubsub/eventTypes/topic.publish", Resource: "projects/p/topics/t"}}},
		"firestore create":  {in: Gen1Trigger{Event: &EventTrigger{EventType: "providers/cloud.firestore/eventTypes/document.create", Resource: "projects/p/databases/(default)/documents/c/d"}}},
		"firestore update":  {in: Gen1Trigger{Event: &EventTrigger{EventType: "providers/cloud.firestore/eventTypes/document.update", Resource: "projects/p/databases/(default)/documents/c/d"}}},
		"firestore delete":  {in: Gen1Trigger{Event: &EventTrigger{EventType: "providers/cloud.firestore/eventTypes/document.delete", Resource: "projects/p/databases/(default)/documents/c/d"}}},
		"firestore write":   {in: Gen1Trigger{Event: &EventTrigger{EventType: "providers/cloud.firestore/eventTypes/document.write", Resource: "projects/p/databases/(default)/documents/c/d"}}},
		"firebase db ref":   {in: Gen1Trigger{Event: &EventTrigger{EventType: "providers/google.firebase.database/eventTypes/ref.write", Resource: "projects/p/instances/i/refs/r"}}},
		"analytics":         {in: Gen1Trigger{Event: &EventTrigger{EventType: "providers/google.firebase.analytics/eventTypes/event.log", Resource: "projects/p/events/e"}}},
		"remoteconfig":      {in: Gen1Trigger{Event: &EventTrigger{EventType: "google.firebase.remoteconfig.update", Resource: "projects/p"}}},
		"auth create":       {in: Gen1Trigger{Event: &EventTrigger{EventType: "providers/firebase.auth/eventTypes/user.create", Resource: "projects/p"}}},
		"auth delete":       {in: Gen1Trigger{Event: &EventTrigger{EventType: "providers/firebase.auth/eventTypes/user.delete", Resource: "projects/p"}}},
		"unknown provider":  {in: Gen1Trigger{Event: &EventTrigger{EventType: "providers/custom.svc/eventTypes/item.created", Resource: "projects/p/items/1"}}},
		"unknown google":    {in: Gen1Trigger{Event: &EventTrigger{EventType: "google.custom.thing.updated", Resource: "projects/p"}}},
		"none":              {in: Gen1Trigger{}, wantErr: true},
		"both":              {in: Gen1Trigger{HTTPS: true, Event: event}, wantErr: true},
		"no eventType":      {in: Gen1Trigger{Event: &EventTrigger{Resource: "r"}}, wantErr: true},
		"no resource":       {in: Gen1Trigger{Event: &EventTrigger{EventType: "e"}}, wantErr: true},
		"bogus eventType":   {in: Gen1Trigger{Event: &EventTrigger{EventType: "bogus", Resource: "zzz"}}, wantErr: true},
		"malformed legacy":  {in: Gen1Trigger{Event: &EventTrigger{EventType: "providers/foo/eventTypes/nodot", Resource: "projects/p"}}, wantErr: true},
		"malformed google":  {in: Gen1Trigger{Event: &EventTrigger{EventType: "google.onlyone", Resource: "projects/p"}}, wantErr: true},
		"unknown bad res":   {in: Gen1Trigger{Event: &EventTrigger{EventType: "google.custom.thing.updated", Resource: "zzz"}}, wantErr: true},
		"unknown trailing":  {in: Gen1Trigger{Event: &EventTrigger{EventType: "providers/custom.svc/eventTypes/item.created", Resource: "projects/p/"}}, wantErr: true},
		"mismatched pubsub": {in: Gen1Trigger{Event: &EventTrigger{EventType: "google.pubsub.topic.publish", Resource: "projects/_/buckets/b"}}, wantErr: true},
		"mismatched rc":     {in: Gen1Trigger{Event: &EventTrigger{EventType: "google.firebase.remoteconfig.update", Resource: "projects/p/topics/t"}}, wantErr: true},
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

func TestFunctionOrderDirection(t *testing.T) {
	m := New(config.NewOptions())
	for _, tc := range []struct {
		field, direction string
		scalar, desc     bool
		invalid          string
	}{
		{"name", "", true, false, ""},
		{"name", "asc", true, false, ""},
		{"name", "desc", true, true, ""},
		{"name", "down", true, false, "down"},
		{"labels", "", false, false, "labels"},
		{"unknown", "desc", false, false, "unknown"},
	} {
		desc, err := m.FunctionOrderDescending(tc.field, tc.direction, tc.scalar)
		if tc.invalid != "" {
			require.True(t, cerrors.IsInvalidArgument(err))
			assert.Contains(t, err.Error(), tc.invalid)
			continue
		}

		require.NoError(t, err)
		assert.Equal(t, tc.desc, desc)
	}
}

func TestCheckFunctionExists(t *testing.T) {
	m := New(config.NewOptions())
	require.NoError(t, m.CheckFunctionExists("fn", true))

	err := m.CheckFunctionExists("fn", false)
	require.True(t, cerrors.IsNotFound(err))
	assert.Equal(t, "function fn not found", cerrors.Message(err))
}

func TestCheckFunctionRevision(t *testing.T) {
	m := New(config.NewOptions())
	require.NoError(t, m.CheckFunctionRevision("fn", EnvironmentGen1, "", "2"))
	require.NoError(t, m.CheckFunctionRevision("fn", EnvironmentGen1, "2", "2"))
	require.NoError(t, m.CheckFunctionRevision("fn", EnvironmentGen2, "9", "fn-0001-abc"))

	err := m.CheckFunctionRevision("fn", EnvironmentGen1, "9", "2")
	require.True(t, cerrors.IsNotFound(err))
	assert.Equal(t, "revision 9 of function fn not found", cerrors.Message(err))
}

func TestCheckRunServiceName(t *testing.T) {
	m := New(config.NewOptions())
	require.NoError(t, m.CheckRunServiceName("fn", false))

	err := m.CheckRunServiceName("fn", true)
	require.True(t, cerrors.IsAlreadyExists(err))
	assert.Equal(t, "Could not create Cloud Run service fn. A Cloud Run service with this name already exists. "+
		"Please redeploy the function with a different name.", cerrors.Message(err))
}

func TestApplyGen1Defaults(t *testing.T) {
	m := New(config.NewOptions())
	var settings driver.Gen1Settings

	m.ApplyGen1Defaults("demo", "fn", &settings)
	assert.Equal(t, driver.Gen1Settings{
		EntryPoint: "fn", MemoryMB: 256, TimeoutSeconds: 60,
		ServiceAccountEmail: "demo@appspot.gserviceaccount.com",
		IngressSettings:     "ALLOW_ALL", DockerRegistry: "ARTIFACT_REGISTRY",
	}, settings)

	custom := driver.Gen1Settings{
		EntryPoint: "handler", MemoryMB: 512, TimeoutSeconds: 120,
		ServiceAccountEmail: "custom@demo.iam.gserviceaccount.com",
		IngressSettings:     "ALLOW_INTERNAL_ONLY", DockerRegistry: "CONTAINER_REGISTRY",
	}
	settings = custom
	m.ApplyGen1Defaults("demo", "fn", &settings)
	assert.Equal(t, custom, settings)
}

func TestCheckFunctionLabels(t *testing.T) {
	m := New(config.NewOptions())
	long := strings.Repeat("é", 63)

	require.NoError(t, m.CheckFunctionLabels(map[string]string{"a": "", "team_1-x": "1_a-", long: long, "資料": "9"}))

	for key, value := range map[string]string{
		"": "v", "A": "v", "1a": "v", "-a": "v", "a.b": "v", long + "a": "v", "a": "V", "b": "a b", "c": long + "a",
	} {
		err := m.CheckFunctionLabels(map[string]string{key: value})
		require.True(t, cerrors.IsInvalidArgument(err), "label %q=%q: %v", key, value, err)
	}
}

func TestCheckFunctionEnvironment(t *testing.T) {
	m := New(config.NewOptions())

	require.NoError(t, m.CheckFunctionEnvironment("env", map[string]string{"A": "a=b", "x_google_a": "", "MY_X_GOOGLE_A": "1"}))

	for key, want := range map[string]string{
		"":          `env: invalid key "", keys can't be an empty string.`,
		"A=B":       `env: invalid key "A=B", keys can't contain the '=' character.`,
		"X_GOOGLE_": `env: invalid key "X_GOOGLE_", keys can't contain the prefix X_GOOGLE_.`,
	} {
		err := m.CheckFunctionEnvironment("env", map[string]string{"OK": "1", key: "v"})
		require.True(t, cerrors.IsInvalidArgument(err))
		assert.Equal(t, want, cerrors.Message(err))
	}
}
