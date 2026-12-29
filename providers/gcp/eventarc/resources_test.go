package eventarc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

func ref(kind, id string) driver.EventarcRef {
	return driver.EventarcRef{Project: "p", Location: "us-central1", Kind: kind, ID: id}
}

func TestChannelConnectionLifecycle(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()

	ch, err := m.CreateEventarcResource(ctx, ref(driver.EventarcChannel, "ch"),
		map[string]any{"provider": "projects/p/locations/us-central1/providers/acme"}, false)
	require.NoError(t, err)
	assert.Equal(t, channelPending, ch.State)
	assert.NotEmpty(t, ch.ActivationToken)
	assert.Contains(t, ch.PubsubTopic, "projects/p/topics/eventarc-channel-us-central1-ch-")

	_, err = m.CreateEventarcResource(ctx, ref(driver.EventarcChannel, "ch"), map[string]any{}, false)
	assert.True(t, cerrors.IsAlreadyExists(err))

	chName := ch.Ref.Name()
	_, err = m.CreateEventarcResource(ctx, ref(driver.EventarcChannelConnection, "c1"),
		map[string]any{"channel": chName, "activationToken": "wrong"}, false)
	assert.True(t, cerrors.IsInvalidArgument(err))

	for _, id := range []string{"c1", "c2"} {
		conn, err := m.CreateEventarcResource(ctx, ref(driver.EventarcChannelConnection, id),
			map[string]any{"channel": chName, "activationToken": ch.ActivationToken}, false)
		require.NoError(t, err)
		assert.NotContains(t, conn.Spec, "activationToken")
	}

	state := func() string {
		got, err := m.GetEventarcResource(ctx, ref(driver.EventarcChannel, "ch"))
		require.NoError(t, err)

		return got.State
	}

	assert.Equal(t, channelActive, state())

	_, err = m.DeleteEventarcResource(ctx, ref(driver.EventarcChannelConnection, "c1"), "", false)
	require.NoError(t, err)
	assert.Equal(t, channelActive, state(), "another connection still serves the channel")

	_, err = m.DeleteEventarcResource(ctx, ref(driver.EventarcChannelConnection, "c2"), "", false)
	require.NoError(t, err)
	assert.Equal(t, channelInactive, state())

	custom, err := m.CreateEventarcResource(ctx, ref(driver.EventarcChannel, "custom"), map[string]any{}, false)
	require.NoError(t, err)
	assert.Equal(t, channelActive, custom.State)
	assert.Empty(t, custom.ActivationToken)
}

func TestAdvancedResourceReferences(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()
	bus := ref(driver.EventarcMessageBus, "bus").Name()
	pipe := ref(driver.EventarcPipeline, "pipe").Name()
	enrollment := map[string]any{"celMatch": "true", "messageBus": bus, "destination": pipe}

	_, err := m.CreateEventarcResource(ctx, ref(driver.EventarcEnrollment, "e"), enrollment, false)
	assert.True(t, cerrors.IsNotFound(err))

	_, err = m.CreateEventarcResource(ctx, ref(driver.EventarcMessageBus, "bus"), map[string]any{"displayName": "d"}, false)
	require.NoError(t, err)

	_, err = m.CreateEventarcResource(ctx, ref(driver.EventarcPipeline, "pipe"), map[string]any{
		"destinations": []any{map[string]any{"topic": "t"}, map[string]any{"topic": "u"}},
	}, false)
	assert.True(t, cerrors.IsInvalidArgument(err), "a pipeline takes one destination")

	_, err = m.CreateEventarcResource(ctx, ref(driver.EventarcPipeline, "pipe"), map[string]any{
		"destinations": []any{map[string]any{"topic": "t"}},
	}, false)
	require.NoError(t, err)

	_, err = m.CreateEventarcResource(ctx, ref(driver.EventarcEnrollment, "e"), enrollment, true)
	require.NoError(t, err)

	_, err = m.GetEventarcResource(ctx, ref(driver.EventarcEnrollment, "e"))
	assert.True(t, cerrors.IsNotFound(err), "validateOnly stores nothing")

	_, err = m.CreateEventarcResource(ctx, ref(driver.EventarcEnrollment, "e"), enrollment, false)
	require.NoError(t, err)

	_, err = m.UpdateEventarcResource(ctx, ref(driver.EventarcEnrollment, "e"),
		map[string]any{"messageBus": "other"}, []string{"messageBus"}, false)
	assert.True(t, cerrors.IsInvalidArgument(err), "messageBus is immutable")

	updated, err := m.UpdateEventarcResource(ctx, ref(driver.EventarcEnrollment, "e"),
		map[string]any{"celMatch": "false"}, []string{"celMatch"}, false)
	require.NoError(t, err)
	assert.Equal(t, "false", updated.Spec["celMatch"])

	_, err = m.UpdateEventarcResource(ctx, ref(driver.EventarcEnrollment, "e"),
		map[string]any{"bogus": "x"}, nil, false)
	assert.True(t, cerrors.IsInvalidArgument(err))

	_, err = m.DeleteEventarcResource(ctx, ref(driver.EventarcEnrollment, "e"), "stale", false)
	assert.Equal(t, cerrors.Aborted, cerrors.GetCode(err))

	_, err = m.DeleteEventarcResource(ctx, ref(driver.EventarcEnrollment, "e"), updated.Etag, false)
	require.NoError(t, err)

	list, err := m.ListEventarcResources(ctx, driver.EventarcRef{Project: "p", Location: "-", Kind: driver.EventarcMessageBus})
	require.NoError(t, err)
	assert.Len(t, list, 1)

	_, err = m.CreateEventarcResource(ctx, ref(driver.EventarcGoogleAPISource, "src"),
		map[string]any{"destination": ref(driver.EventarcMessageBus, "none").Name()}, false)
	assert.True(t, cerrors.IsNotFound(err))

	_, err = m.CreateEventarcResource(ctx, ref(driver.EventarcMessageBus, "Bad_ID"), map[string]any{}, false)
	assert.True(t, cerrors.IsInvalidArgument(err))
}

func TestGoogleChannelConfigAndProviders(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()
	cfg := ref(driver.EventarcGoogleChannelConfig, "")

	got, err := m.GetEventarcResource(ctx, cfg)
	require.NoError(t, err)
	assert.Empty(t, got.Spec)

	_, err = m.CreateEventarcResource(ctx, cfg, map[string]any{}, false)
	assert.True(t, cerrors.IsInvalidArgument(err))

	_, err = m.UpdateEventarcResource(ctx, cfg, map[string]any{"cryptoKeyName": "k"}, []string{"cryptoKeyName"}, false)
	require.NoError(t, err)

	got, err = m.GetEventarcResource(ctx, cfg)
	require.NoError(t, err)
	assert.Equal(t, "k", got.Spec["cryptoKeyName"])

	providers := m.EventarcProviders(ctx)
	require.NotEmpty(t, providers)
	assert.Equal(t, "firestore.googleapis.com", providers[0].ID)
}

func TestValidResourceIDAndTransportName(t *testing.T) {
	for id, want := range map[string]bool{"a": true, "trig-1": true, "1a": false, "a-": false, "a_b": false, "": false} {
		assert.Equal(t, want, driver.ValidEventarcID(id), id)
	}

	assert.Equal(t, driver.EventarcTransportName("x", "u"), driver.EventarcTransportName("x", "u"))
	assert.Regexp(t, `^eventarc-x-\d{3}$`, driver.EventarcTransportName("x", "u"))
}

func TestDeliverToTriggerReportsDestinationResult(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()

	var status atomic.Int32

	status.Store(http.StatusInternalServerError)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(int(status.Load()))
	}))
	t.Cleanup(srv.Close)

	createTestChannel(t, m, "bus")
	setTrigger(t, m, "bus", "trg", typeFilterPattern(t, pubsubEventType),
		&triggerDestination{HTTPEndpoint: &httpDestination{URI: srv.URL}})

	event := func() *driver.Event { return &driver.Event{DetailType: pubsubEventType, Detail: `{}`} }

	assert.False(t, m.DeliverToTrigger(ctx, "bus", "trg", event()))

	status.Store(http.StatusOK)
	assert.True(t, m.DeliverToTrigger(ctx, "bus", "trg", event()))
	assert.True(t, m.DeliverToTrigger(ctx, "bus", "gone", event()), "an event for a deleted trigger is dropped")

	refs := m.MatchingTriggers(ctx, event())
	assert.Equal(t, []driver.EventarcTriggerRef{{Bus: "bus", Name: "trg"}}, refs)
	assert.Empty(t, m.MatchingTriggers(ctx, &driver.Event{DetailType: "other"}))
}

func TestGetEventarcProvider(t *testing.T) {
	m, _ := newTestMock()

	got, err := m.GetEventarcProvider(t.Context(), ref("providers", "storage.googleapis.com"))
	require.NoError(t, err)
	assert.Equal(t, "storage.googleapis.com", got.ID)

	_, err = m.GetEventarcProvider(t.Context(), ref("providers", "none"))
	assert.True(t, cerrors.IsNotFound(err), "%v", err)
}
