package eventgrid

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const accountID = "/subscriptions/s1/resourceGroups/rg1/providers/Microsoft.Storage/storageAccounts/acct1"

// publishBlobEvent publishes the event a storage account raises, and returns
// how many event subscriptions match it.
func publishBlobEvent(t *testing.T, m *Mock) int {
	t.Helper()

	event := driver.Event{EventBus: "acct1", Topic: accountID, DetailType: "Microsoft.Storage.BlobCreated", Detail: "{}"}

	out, err := m.PutEvents(context.Background(), []driver.Event{event})
	require.NoError(t, err)
	require.Equal(t, 1, out.SuccessCount, "the source has no delivery bus")

	return len(m.MatchedRules(&event))
}

func hook(name string) driver.EventGridSubscription {
	return driver.EventGridSubscription{Name: name, Properties: json.RawMessage(destinationJSON(""))}
}

func TestSystemTopicLifecycle(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	in := driver.EventGridSystemTopicInput{Source: accountID, TopicType: "Microsoft.Storage.StorageAccounts", Tags: map[string]string{"a": "1"}}

	st, err := m.CreateOrUpdateSystemTopic(ctx, ref("st1"), in)
	require.NoError(t, err)
	assert.Equal(t, &driver.EventGridSystemTopic{
		Subscription: "s1", ResourceGroup: "rg1", Name: "st1", Location: "global", Source: accountID,
		TopicType: "Microsoft.Storage.StorageAccounts", Tags: map[string]string{"a": "1"},
	}, st)

	assert.Zero(t, publishBlobEvent(t, m), "nobody subscribed yet")

	st, err = m.SetSystemTopicTags(ctx, ref("st1"), map[string]string{"b": "2"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"b": "2"}, st.Tags)

	// A replace without a source keeps it, and the event subscriptions.
	require.NoError(t, m.PutSystemTopicSubscription(ctx, ref("st1"), hook("es1")))

	st, err = m.CreateOrUpdateSystemTopic(ctx, ref("st1"), driver.EventGridSystemTopicInput{Location: "eastus"})
	require.NoError(t, err)
	assert.Equal(t, accountID, st.Source)
	assert.Equal(t, 1, publishBlobEvent(t, m))

	existed, err := m.DeleteSystemTopic(ctx, ref("st1"))
	require.NoError(t, err)
	assert.True(t, existed)
	assert.Zero(t, publishBlobEvent(t, m), "a deleted system topic still delivers")

	existed, err = m.DeleteSystemTopic(ctx, ref("st1"))
	require.NoError(t, err)
	assert.False(t, existed)
}

func TestSystemTopicSubscriptions(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateOrUpdateSystemTopic(ctx, ref("st1"), driver.EventGridSystemTopicInput{Source: accountID})
	require.NoError(t, err)

	for _, name := range []string{"b", "a"} {
		require.NoError(t, m.PutSystemTopicSubscription(ctx, ref("st1"), hook(name)))
	}

	list, err := m.ListSystemTopicSubscriptions(ctx, ref("st1"))
	require.NoError(t, err)
	assert.Equal(t, []driver.EventGridSubscription{hook("a"), hook("b")}, list)

	got, err := m.GetSystemTopicSubscription(ctx, ref("st1"), "a")
	require.NoError(t, err)
	assert.Equal(t, hook("a"), *got)
	assert.Equal(t, 2, publishBlobEvent(t, m))

	existed, err := m.DeleteSystemTopicSubscription(ctx, ref("st1"), "a")
	require.NoError(t, err)
	assert.True(t, existed)
	assert.Equal(t, 1, publishBlobEvent(t, m))

	for _, topic := range []string{"st1", "absent"} {
		existed, err = m.DeleteSystemTopicSubscription(ctx, ref(topic), "a")
		require.NoError(t, err)
		assert.False(t, existed)

		_, err = m.GetSystemTopicSubscription(ctx, ref(topic), "a")
		assert.True(t, errors.IsNotFound(err))
	}

	assert.True(t, errors.IsInvalidArgument(m.PutSystemTopicSubscription(ctx, ref("st1"), hook(""))))
	assert.True(t, errors.IsNotFound(m.PutSystemTopicSubscription(ctx, ref("absent"), hook("a"))))

	_, err = m.ListSystemTopicSubscriptions(ctx, ref("absent"))
	assert.True(t, errors.IsNotFound(err))
	_, err = m.GetSystemTopic(ctx, ref("absent"))
	assert.True(t, errors.IsNotFound(err))
	_, err = m.SetSystemTopicTags(ctx, ref("absent"), nil)
	assert.True(t, errors.IsNotFound(err))
}

func TestPurgeSystemTopicsStopsDelivery(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	other := driver.EventGridRef{Subscription: "s1", ResourceGroup: "rg2", Name: "st2"}

	for i, r := range []driver.EventGridRef{ref("st1"), other} {
		_, err := m.CreateOrUpdateSystemTopic(ctx, r, driver.EventGridSystemTopicInput{Source: accountID})
		require.NoError(t, err)
		require.NoError(t, m.PutSystemTopicSubscription(ctx, r, hook([]string{"es1", "es2"}[i])))
	}

	require.Equal(t, 2, publishBlobEvent(t, m))
	require.NoError(t, m.Purge(ctx, scope.Scope{Subscription: "S1", ResourceGroup: "RG1"}))

	list, err := m.ListSystemTopics(ctx, "s1", "")
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "st2", list[0].Name)
	assert.Equal(t, 1, publishBlobEvent(t, m))
}

// TestSystemTopicSourceChangeMovesDelivery: the event subscriptions listen to
// the new source only.
func TestSystemTopicSourceChangeMovesDelivery(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	for _, source := range []string{siblingID, accountID, siblingID} {
		_, err := m.CreateOrUpdateSystemTopic(ctx, ref("st1"), driver.EventGridSystemTopicInput{Source: source})
		require.NoError(t, err)
		require.NoError(t, m.PutSystemTopicSubscription(ctx, ref("st1"), hook("es1")))

		if source == accountID {
			assert.Equal(t, 1, publishBlobEvent(t, m))
		}
	}

	assert.Zero(t, publishBlobEvent(t, m), "the old source still delivers")
}

// matchedDestinations returns the webhook of every event subscription that a
// blob event of the account reaches, sorted.
func matchedDestinations(t *testing.T, m *Mock) []string {
	t.Helper()

	event := driver.Event{EventBus: "acct1", Topic: accountID, DetailType: "Microsoft.Storage.BlobCreated", Detail: "{}"}
	urls := []string{}

	for _, rule := range m.MatchedRules(&event) {
		urls = append(urls, parseSubscriptionDestination(rule.Description).EndpointURL)
	}

	slices.Sort(urls)

	return urls
}

func hookTo(name, url string) driver.EventGridSubscription {
	return driver.EventGridSubscription{Name: name, Properties: json.RawMessage(destinationJSON(url))}
}

// TestSystemTopicsOnOneSourceKeepTheirOwnDelivery: event subscriptions of the
// same name on two system topics of one source never touch each other.
func TestSystemTopicsOnOneSourceKeepTheirOwnDelivery(t *testing.T) {
	const urlA, urlB, urlC = "http://127.0.0.1/a", "http://127.0.0.1/b", "http://127.0.0.1/c"

	other := driver.EventGridRef{Subscription: "s1", ResourceGroup: "rg2", Name: "st1"}

	start := func(t *testing.T) *Mock {
		t.Helper()

		m, _ := newTestMock()

		for url, r := range map[string]driver.EventGridRef{urlA: ref("st1"), urlB: other} {
			_, err := m.CreateOrUpdateSystemTopic(t.Context(), r, driver.EventGridSystemTopicInput{Source: accountID})
			require.NoError(t, err)
			require.NoError(t, m.PutSystemTopicSubscription(t.Context(), r, hookTo("es", url)))
		}

		require.Equal(t, []string{urlA, urlB}, matchedDestinations(t, m))

		return m
	}

	for name, tc := range map[string]struct {
		change func(ctx context.Context, m *Mock) error
		want   []string
	}{
		"update": {func(ctx context.Context, m *Mock) error {
			return m.PutSystemTopicSubscription(ctx, ref("st1"), hookTo("es", urlC))
		}, []string{urlB, urlC}},
		"delete the subscription": {func(ctx context.Context, m *Mock) error {
			_, err := m.DeleteSystemTopicSubscription(ctx, ref("st1"), "es")
			return err
		}, []string{urlB}},
		"delete the topic": {func(ctx context.Context, m *Mock) error {
			_, err := m.DeleteSystemTopic(ctx, ref("st1"))
			return err
		}, []string{urlB}},
		"delete the group": {func(ctx context.Context, m *Mock) error {
			return m.Purge(ctx, scope.Scope{Subscription: "s1", ResourceGroup: "rg1"})
		}, []string{urlB}},
		"move to another source": {func(ctx context.Context, m *Mock) error {
			_, err := m.CreateOrUpdateSystemTopic(ctx, ref("st1"), driver.EventGridSystemTopicInput{Source: siblingID})
			return err
		}, []string{urlB}},
	} {
		t.Run(name, func(t *testing.T) {
			m := start(t)
			require.NoError(t, tc.change(t.Context(), m))
			assert.Equal(t, tc.want, matchedDestinations(t, m))
		})
	}

	t.Run("restore", func(t *testing.T) {
		seg, err := snapshottest.Take(t.Context(), start(t), snapshot.Options{})
		require.NoError(t, err)

		m, _ := newTestMock()
		require.NoError(t, m.Restore(t.Context(), seg))
		require.Equal(t, []string{urlA, urlB}, matchedDestinations(t, m))

		_, err = m.DeleteSystemTopicSubscription(t.Context(), ref("st1"), "es")
		require.NoError(t, err)
		assert.Equal(t, []string{urlB}, matchedDestinations(t, m))
	})
}
