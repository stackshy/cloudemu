package eventgrid

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	subID     = "/subscriptions/s1"
	groupID   = "/subscriptions/s1/resourceGroups/rg1"
	nestedID  = accountID + "/blobServices/default"
	siblingID = accountID + "0"
)

func putScoped(t *testing.T, m *Mock, scopes ...string) {
	t.Helper()

	for _, sc := range scopes {
		_, err := m.PutScopedSubscription(context.Background(), sc, hook("es"))
		require.NoError(t, err)
	}
}

func scopesOf(t *testing.T, m *Mock) []string {
	t.Helper()

	out := make([]string, 0, m.scopedSubs.Len())
	for _, sub := range m.scopedSubs.SortedValues() {
		out = append(out, sub.Scope)
	}

	return out
}

func TestScopedSubscriptionLifecycle(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	putScoped(t, m, accountID)
	assert.Equal(t, 1, publishBlobEvent(t, m))

	// An update replaces the keys it names, keeps the rest, and moves the
	// delivery to the new filter.
	patch := json.RawMessage(`{"filter":{"includedEventTypes":["Microsoft.Storage.BlobDeleted"]}}`)

	got, err := m.UpdateScopedSubscription(ctx, accountID, "es", patch)
	require.NoError(t, err)
	assert.Contains(t, string(got.Properties), `"destination"`)
	assert.Contains(t, string(got.Properties), "BlobDeleted")
	assert.Zero(t, publishBlobEvent(t, m))

	same, err := m.GetScopedSubscription(ctx, accountID, "ES")
	require.NoError(t, err)
	assert.Equal(t, got, same)

	existed, err := m.DeleteScopedSubscription(ctx, accountID, "es")
	require.NoError(t, err)
	assert.True(t, existed)

	existed, err = m.DeleteScopedSubscription(ctx, accountID, "es")
	require.NoError(t, err)
	assert.False(t, existed)

	_, err = m.GetScopedSubscription(ctx, accountID, "es")
	assert.True(t, errors.IsNotFound(err))
	_, err = m.UpdateScopedSubscription(ctx, accountID, "es", patch)
	assert.True(t, errors.IsNotFound(err))
	_, err = m.PutScopedSubscription(ctx, accountID, hook(""))
	assert.True(t, errors.IsInvalidArgument(err))
}

// TestScopedSubscriptionOtherCasing: a scope in another casing replaces the
// event subscription, and its delivery rule with it.
func TestScopedSubscriptionOtherCasing(t *testing.T) {
	m, _ := newTestMock()
	upper := strings.ReplaceAll(accountID, "acct1", "ACCT1")

	putScoped(t, m, accountID, upper)
	assert.Equal(t, []string{upper}, scopesOf(t, m))
	assert.Zero(t, publishBlobEvent(t, m), "the replaced rule still delivers")

	putScoped(t, m, accountID)
	assert.Equal(t, 1, publishBlobEvent(t, m))
}

func TestListScopedSubscriptions(t *testing.T) {
	m, _ := newTestMock()
	putScoped(t, m, subID, groupID, accountID, "/subscriptions/s1/resourceGroups/rg10", "/subscriptions/s2")

	for scopeID, want := range map[string][]string{
		subID:     {subID, groupID, "/subscriptions/s1/resourceGroups/rg10"},
		groupID:   {groupID},
		accountID: {accountID},
		nestedID:  {},
	} {
		list, err := m.ListScopedSubscriptions(context.Background(), scopeID)
		require.NoError(t, err)

		got := make([]string, 0, len(list))
		for i := range list {
			got = append(got, list[i].Scope)
		}

		assert.Equal(t, want, got, "list at %s", scopeID)
	}
}

// TestDeleteScopedSubscriptionsUnder: the event subscriptions of a deleted
// resource go with it, those of a sibling whose name shares a prefix stay.
func TestDeleteScopedSubscriptionsUnder(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	putScoped(t, m, accountID, nestedID, siblingID, groupID)

	require.NoError(t, m.DeleteScopedSubscriptionsUnder(ctx, accountID))
	assert.ElementsMatch(t, []string{siblingID, groupID}, scopesOf(t, m))
	assert.Zero(t, publishBlobEvent(t, m), "the event subscription of a deleted account still delivers")

	assert.True(t, errors.IsInvalidArgument(m.DeleteScopedSubscriptionsUnder(ctx, "/")))

	require.NoError(t, m.Purge(ctx, scope.Scope{Subscription: "s1", ResourceGroup: "rg1"}))
	assert.Empty(t, scopesOf(t, m))
}

// TestMoveScopedSubscriptions: the moved resource and anything nested under it
// go to the new group with their deliveries; a sibling whose name shares a
// prefix and the group itself stay.
func TestMoveScopedSubscriptions(t *testing.T) {
	const newGroup = "/subscriptions/s2/resourceGroups/Dst"

	ctx := context.Background()
	m, _ := newTestMock()
	putScoped(t, m, accountID, nestedID, siblingID, groupID)

	mv := scope.Move{
		// The request spelled the id in another casing.
		ResourceID: "/SUBSCRIPTIONS/S1/resourcegroups/RG1/providers/microsoft.storage/storageaccounts/ACCT1",
		OldRoot:    "/subscriptions/S1/resourceGroups/RG1",
		NewRoot:    newGroup,
	}
	require.NoError(t, m.MoveScopedSubscriptions(ctx, mv))

	moved := newGroup + "/providers/Microsoft.Storage/storageAccounts/acct1"
	assert.ElementsMatch(t, []string{moved, moved + "/blobServices/default", siblingID, groupID}, scopesOf(t, m))
	assert.Equal(t, 1, publishBlobEvent(t, m))

	existed, err := m.DeleteScopedSubscription(ctx, moved, "es")
	require.NoError(t, err)
	assert.True(t, existed)
	assert.Zero(t, publishBlobEvent(t, m), "the old delivery rule outlived the move")
}

// TestPurgeTree: the event subscriptions of a deleted resource go with it, also
// those below it.
func TestPurgeTree(t *testing.T) {
	m, _ := newTestMock()
	putScoped(t, m, accountID, nestedID, siblingID, groupID)

	require.NoError(t, m.PurgeTree(context.Background(), accountID))
	assert.ElementsMatch(t, []string{siblingID, groupID}, scopesOf(t, m))
}
