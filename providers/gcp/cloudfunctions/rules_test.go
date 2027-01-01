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
	event := &driver.Gen1EventTrigger{EventType: "google.pubsub.topic.publish", Resource: "projects/p/topics/t"}

	for name, tc := range map[string]struct {
		in      driver.Gen1Trigger
		wantErr bool
	}{
		"https":        {in: driver.Gen1Trigger{HTTPS: true}},
		"event":        {in: driver.Gen1Trigger{Event: event}},
		"none":         {in: driver.Gen1Trigger{}, wantErr: true},
		"both":         {in: driver.Gen1Trigger{HTTPS: true, Event: event}, wantErr: true},
		"no eventType": {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{Resource: "r"}}, wantErr: true},
		"no resource":  {in: driver.Gen1Trigger{Event: &driver.Gen1EventTrigger{EventType: "e"}}, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			err := ValidateGen1Trigger(tc.in)
			assert.Equal(t, tc.wantErr, cerrors.IsInvalidArgument(err), "got %v", err)
		})
	}

	assert.Error(t, ValidateGen2EventTrigger(""))
	assert.NoError(t, ValidateGen2EventTrigger("google.cloud.pubsub.topic.v1.messagePublished"))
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

func TestNewGen1Function(t *testing.T) {
	m := newTestMock()
	cfg := driver.FunctionConfig{Name: "f"}

	if err := m.NewGen1Function(t.Context(), &cfg, false); err != nil || cfg.Memory != 256 || cfg.Timeout != 60 {
		t.Errorf("defaults = %d MB, %d s, %v", cfg.Memory, cfg.Timeout, err)
	}

	if err := m.NewGen1Function(t.Context(), &cfg, true); !cerrors.IsInvalidArgument(err) {
		t.Errorf("source without an entry point = %v, want InvalidArgument", err)
	}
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
