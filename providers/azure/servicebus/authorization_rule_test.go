package servicebus

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

func TestAuthorizationRules(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	putNamespace(t, m, "Standard")
	putTopicTree(t, m)

	scope := &driver.AzureAuthorizationScope{Namespace: testNS}

	root, err := m.GetAuthorizationRule(ctx, scope, "RootManageSharedAccessKey")
	require.NoError(t, err)
	assert.Equal(t, []string{"Listen", "Send", "Manage"}, root.Rights)
	assert.NotEmpty(t, root.PrimaryKey)
	assert.NotEqual(t, root.PrimaryKey, root.SecondaryKey)

	// New rights keep the keys.
	got, err := m.PutAuthorizationRule(ctx, scope, "RootManageSharedAccessKey", []string{"Send"})
	require.NoError(t, err)
	assert.Equal(t, []string{"Send"}, got.Rights)
	assert.Equal(t, root.PrimaryKey, got.PrimaryKey)

	got, err = m.RegenerateAuthorizationKey(ctx, scope, "RootManageSharedAccessKey", "secondarykey", "chosen")
	require.NoError(t, err)
	assert.Equal(t, "chosen", got.SecondaryKey)
	assert.Equal(t, root.PrimaryKey, got.PrimaryKey)

	got, err = m.RegenerateAuthorizationKey(ctx, scope, "RootManageSharedAccessKey", "PrimaryKey", "")
	require.NoError(t, err)
	assert.NotEqual(t, root.PrimaryKey, got.PrimaryKey)

	_, err = m.RegenerateAuthorizationKey(ctx, scope, "RootManageSharedAccessKey", "Third", "")
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)
	_, err = m.RegenerateAuthorizationKey(ctx, scope, "missing", "PrimaryKey", "")
	assert.True(t, cerrors.IsNotFound(err), "%v", err)
	_, err = m.GetAuthorizationRule(ctx, scope, "missing")
	assert.True(t, cerrors.IsNotFound(err), "%v", err)

	for _, rights := range [][]string{nil, {"Read"}, {""}, {"Manage", "Send"}} {
		_, err = m.PutAuthorizationRule(ctx, scope, "r", rights)
		assert.True(t, cerrors.IsInvalidArgument(err), "%v: %v", rights, err)
	}

	// A topic has its own rules, at most 12.
	topic := &driver.AzureAuthorizationScope{Namespace: testNS, Topic: "events"}
	for i := range maxAuthRulesPerScope {
		_, err = m.PutAuthorizationRule(ctx, topic, fmt.Sprintf("r%d", i), []string{"Listen"})
		require.NoError(t, err)
	}

	_, err = m.PutAuthorizationRule(ctx, topic, "one-more", []string{"Listen"})
	assert.Equal(t, "the maximum number of authorization rules has been reached", cerrors.Message(err))

	existed, err := m.DeleteAuthorizationRule(ctx, topic, "r0")
	require.NoError(t, err)
	assert.True(t, existed)

	rules, err := m.ListAuthorizationRules(ctx, topic)
	require.NoError(t, err)
	assert.Len(t, rules, maxAuthRulesPerScope-1)

	rules, err = m.ListAuthorizationRules(ctx, scope)
	require.NoError(t, err)
	assert.Len(t, rules, 1)
}
