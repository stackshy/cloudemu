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
	event := &driver.Gen1EventTrigger{EventType: "google.pubsub.topic.publish", Resource: "projects/p/topics/t"}

	for name, tc := range map[string]struct {
		in      driver.Gen1Trigger
		wantErr bool
	}{
		"https":             {in: driver.Gen1Trigger{HTTPS: true}},
		"event":             {in: driver.Gen1Trigger{Event: event}},
		"storage event":     {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "google.storage.object.finalize", Resource: "projects/_/buckets/b"}}},
		"storage delete":    {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "google.storage.object.delete", Resource: "projects/p/buckets/b"}}},
		"storage archive":   {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "google.storage.object.archive", Resource: "projects/_/buckets/b"}}},
		"storage meta":      {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "google.storage.object.metadataUpdate", Resource: "projects/_/buckets/b"}}},
		"storage legacy":    {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "providers/cloud.storage/eventTypes/object.change", Resource: "projects/_/buckets/b"}}},
		"pubsub legacy":     {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "providers/cloud.pubsub/eventTypes/topic.publish", Resource: "projects/p/topics/t"}}},
		"firestore create":  {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "providers/cloud.firestore/eventTypes/document.create", Resource: "projects/p/databases/(default)/documents/c/d"}}},
		"firestore update":  {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "providers/cloud.firestore/eventTypes/document.update", Resource: "projects/p/databases/(default)/documents/c/d"}}},
		"firestore delete":  {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "providers/cloud.firestore/eventTypes/document.delete", Resource: "projects/p/databases/(default)/documents/c/d"}}},
		"firestore write":   {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "providers/cloud.firestore/eventTypes/document.write", Resource: "projects/p/databases/(default)/documents/c/d"}}},
		"firebase db ref":   {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "providers/google.firebase.database/eventTypes/ref.write", Resource: "projects/p/instances/i/refs/r"}}},
		"analytics":         {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "providers/google.firebase.analytics/eventTypes/event.log", Resource: "projects/p/events/e"}}},
		"remoteconfig":      {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "google.firebase.remoteconfig.update", Resource: "projects/p"}}},
		"auth create":       {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "providers/firebase.auth/eventTypes/user.create", Resource: "projects/p"}}},
		"auth delete":       {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "providers/firebase.auth/eventTypes/user.delete", Resource: "projects/p"}}},
		"unknown provider":  {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "providers/custom.svc/eventTypes/item.created", Resource: "projects/p/items/1"}}},
		"unknown google":    {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "google.custom.thing.updated", Resource: "projects/p"}}},
		"none":              {in: driver.Gen1Trigger{}, wantErr: true},
		"both":              {in: driver.Gen1Trigger{HTTPS: true, Event: event}, wantErr: true},
		"no eventType":      {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{Resource: "r"}}, wantErr: true},
		"no resource":       {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "e"}}, wantErr: true},
		"bogus eventType":   {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "bogus", Resource: "zzz"}}, wantErr: true},
		"malformed legacy":  {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "providers/foo/eventTypes/nodot", Resource: "projects/p"}}, wantErr: true},
		"malformed google":  {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "google.onlyone", Resource: "projects/p"}}, wantErr: true},
		"unknown bad res":   {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "google.custom.thing.updated", Resource: "zzz"}}, wantErr: true},
		"unknown trailing":  {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "providers/custom.svc/eventTypes/item.created", Resource: "projects/p/"}}, wantErr: true},
		"mismatched pubsub": {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "google.pubsub.topic.publish", Resource: "projects/_/buckets/b"}}, wantErr: true},
		"mismatched rc":     {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "google.firebase.remoteconfig.update", Resource: "projects/p/topics/t"}}, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			err := ValidateGen1Trigger(tc.in)
			assert.Equal(t, tc.wantErr, cerrors.IsInvalidArgument(err), "got %v", err)
		})
	}

	assert.Error(t, ValidateGen2EventTrigger(&driver.Gen2EventTrigger{}))
	assert.Error(t, ValidateGen2EventTrigger(&driver.Gen2EventTrigger{EventType: "bogus", PubsubTopic: "zz"}))
	assert.Error(t, ValidateGen2EventTrigger(&driver.Gen2EventTrigger{EventType: "google.cloud.storage.object.v1.finalized"}))
	assert.NoError(t, ValidateGen2EventTrigger(&driver.Gen2EventTrigger{
		EventType:   "google.cloud.pubsub.topic.v1.messagePublished",
		PubsubTopic: "projects/p/topics/t",
	}))
	assert.NoError(t, ValidateGen2EventTrigger(&driver.Gen2EventTrigger{
		EventType:    "google.cloud.storage.object.v1.finalized",
		EventFilters: []driver.Gen2EventFilter{{Attribute: "bucket", Value: "b"}},
	}))

	audit := &driver.Gen2EventTrigger{
		EventType:    "google.cloud.audit.log.v1.written",
		EventFilters: []driver.Gen2EventFilter{{Attribute: "serviceName", Value: "storage.googleapis.com"}},
	}
	assert.Error(t, ValidateGen2EventTrigger(audit), "an audit log trigger needs a methodName filter too")

	audit.EventFilters = append(audit.EventFilters, driver.Gen2EventFilter{Attribute: "methodName", Value: "storage.objects.create"})
	assert.NoError(t, ValidateGen2EventTrigger(audit))
}

func TestRuntimesStageFollowsClock(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clock)))

	stages := map[string]string{}
	all, err := m.ListRuntimes(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	for _, r := range all {
		stages[r.Environment+"/"+r.Name] = r.Stage
	}

	require.Equal(t, "GA", stages["GEN_2/nodejs22"])
	require.Equal(t, "GA", stages["GEN_1/nodejs22"])
	require.Equal(t, "DEPRECATED", stages["GEN_2/nodejs20"])
	require.Equal(t, "DECOMMISSIONED", stages["GEN_2/nodejs18"])
	require.NotContains(t, stages, "GEN_1/nodejs24", "nodejs24 is 2nd gen only")

	clock.Set(time.Date(2027, 11, 1, 0, 0, 0, 0, time.UTC))

	all, err = m.ListRuntimes(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	for _, r := range all {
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
			err := m.validateRuntime("function.runtime", tc.runtime, tc.env)
			assert.Equal(t, tc.wantErr, cerrors.IsInvalidArgument(err), "got %v", err)
		})
	}

	clock.Set(time.Date(2027, 11, 1, 0, 0, 0, 0, time.UTC))
	assert.True(t, cerrors.IsInvalidArgument(m.validateRuntime("function.runtime", "nodejs22", EnvironmentGen2)))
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

func TestCheckFunctionRevision(t *testing.T) {
	m := New(config.NewOptions())
	name := "projects/p/locations/l/functions/fn"

	require.NoError(t, m.CheckFunctionRevision(name, "", "2"))
	require.NoError(t, m.CheckFunctionRevision(name, "2", "2"))

	err := m.CheckFunctionRevision(name, "9", "2")
	require.True(t, cerrors.IsNotFound(err))
	assert.Equal(t, "revision 9 of function fn not found", cerrors.Message(err))
}

func TestNewGen1Function(t *testing.T) {
	m := newTestMock()
	cfg := driver.FunctionConfig{Name: "projects/p/locations/us-central1/functions/f"}

	require.NoError(t, m.NewGen1Deployment(t.Context(), &cfg))
	assert.Equal(t, "f", cfg.Handler)
	assert.Equal(t, 256, cfg.Memory)
	assert.Equal(t, 60, cfg.Timeout)
}

// The rules of a deploy hold for Go library callers too, not only for the REST
// API.
func TestOperationsApplyDeployRules(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	ok := driver.FunctionConfig{Name: "f", Runtime: "python312"}

	for name, change := range map[string]func(*driver.FunctionConfig){
		"memory":   func(c *driver.FunctionConfig) { c.Memory = 300 },
		"timeout":  func(c *driver.FunctionConfig) { c.Timeout = 900 },
		"location": func(c *driver.FunctionConfig) { c.Name = "projects/p/locations/mars-north1/functions/f" },
		"runtime":  func(c *driver.FunctionConfig) { c.Runtime = "cobol99" },
		"label":    func(c *driver.FunctionConfig) { c.Tags = map[string]string{"BAD KEY": "v"} },
		"env":      func(c *driver.FunctionConfig) { c.Environment = map[string]string{"X_GOOGLE_A": "v"} },
	} {
		cfg := ok
		change(&cfg)

		_, err := m.CreateFunction(ctx, cfg)
		assert.True(t, cerrors.IsInvalidArgument(err), "create with bad %s: %v", name, err)
	}

	_, err := m.CreateFunction(ctx, ok)
	require.NoError(t, err)

	for _, cfg := range []driver.FunctionConfig{{Memory: 300}, {Timeout: 900}, {Runtime: "cobol99"}} {
		_, err = m.UpdateFunction(ctx, "f", cfg)
		assert.True(t, cerrors.IsInvalidArgument(err), "update %+v: %v", cfg, err)
	}

	name := "projects/p/locations/us-central1/functions/f"
	err = m.PutGen1Metadata(ctx, name, driver.Gen1Metadata{MinInstances: 2, MaxInstances: 1})
	assert.True(t, cerrors.IsInvalidArgument(err), "put metadata: %v", err)

	err = m.BumpGen1Metadata(ctx, name, driver.Gen1Metadata{MinInstances: -1}, nil)
	assert.True(t, cerrors.IsInvalidArgument(err), "bump metadata: %v", err)
}

func TestCheckGen1Name(t *testing.T) {
	m := newTestMock()

	if err := m.CheckGen1Name(t.Context(), "projects/p/locations/l/functions/f"); err != nil {
		t.Errorf("a name no 2nd gen function has: %v", err)
	}
}

// A deploy from an archive object that is empty is refused before anything is
// stored.
func TestEmptySourceArchiveRefused(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()

	cfg := engineFuncConfig()
	cfg.Code, cfg.SourceArchiveURL = nil, "gs://b/empty.zip"

	_, err := m.CreateFunction(ctx, cfg)
	assertCode(t, cerrors.InvalidArgument, err)

	cfg.Code = []byte("zip")
	_, err = m.CreateFunction(ctx, cfg)
	requireNoError(t, err)

	cfg.Code = nil
	_, err = m.UpdateFunction(ctx, cfg.Name, cfg)
	assertCode(t, cerrors.InvalidArgument, err)
}

func TestCheckFunctionLabels(t *testing.T) {
	long := strings.Repeat("é", 63)

	require.NoError(t, checkLabels(map[string]string{"a": "", "team_1-x": "1_a-", long: long, "資料": "9"}))

	for key, value := range map[string]string{
		"": "v", "A": "v", "1a": "v", "-a": "v", "a.b": "v", long + "a": "v", "a": "V", "b": "a b", "c": long + "a",
	} {
		err := checkLabels(map[string]string{key: value})
		require.True(t, cerrors.IsInvalidArgument(err), "label %q=%q: %v", key, value, err)
	}
}

func TestCheckFunctionEnvironment(t *testing.T) {

	require.NoError(t, checkEnvironment("env", map[string]string{"A": "a=b", "x_google_a": "", "MY_X_GOOGLE_A": "1"}))

	for key, want := range map[string]string{
		"":          `env: invalid key "", keys can't be an empty string.`,
		"A=B":       `env: invalid key "A=B", keys can't contain the '=' character.`,
		"X_GOOGLE_": `env: invalid key "X_GOOGLE_", keys can't contain the prefix X_GOOGLE_.`,
	} {
		err := checkEnvironment("env", map[string]string{"OK": "1", key: "v"})
		require.True(t, cerrors.IsInvalidArgument(err))
		assert.Equal(t, want, cerrors.Message(err))
	}
}
