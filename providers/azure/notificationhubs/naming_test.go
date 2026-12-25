package notificationhubs

import (
	"context"
	"fmt"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/notification/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func inGroup(rg string) scope.Scope { return scope.Scope{Subscription: "sub-1", ResourceGroup: rg} }

func TestCreateHubNeedsNamespace(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	hub := driver.TopicConfig{Name: "ns1/hub1", Scope: inGroup("rg-1")}

	_, err := m.CreateTopic(ctx, hub)
	require.True(t, cerrors.IsNotFound(err), "err = %v", err)
	assert.Equal(t, "Can not perform requested operation on nested resource. Parent resource 'ns1' not found.", cerrors.Message(err))

	_, err = m.CreateTopic(ctx, driver.TopicConfig{Name: "ns1", Scope: inGroup("rg-2")})
	require.NoError(t, err)

	_, err = m.CreateTopic(ctx, hub)
	require.True(t, cerrors.IsNotFound(err), "namespace of another group accepted: %v", err)

	hub.Scope = inGroup("RG-2")
	info, err := m.CreateTopic(ctx, hub)
	require.NoError(t, err)
	assert.Equal(t, "/subscriptions/sub-1/resourceGroups/RG-2/providers/Microsoft.NotificationHubs/namespaces/ns1/notificationHubs/hub1",
		info.ResourceID)
}

func TestNamespaceNameHasOneOwner(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateTopic(ctx, driver.TopicConfig{Name: "Shared", Scope: inGroup("rg-1"), Region: "westus"})
	require.NoError(t, err)

	taken := driver.TopicConfig{Name: "shared", Scope: inGroup("rg-2"), Tags: map[string]string{"a": "b"}}

	_, err = m.CreateTopic(ctx, taken)
	require.True(t, cerrors.IsAlreadyExists(err), "create: %v", err)
	assert.Contains(t, cerrors.Message(err), "is not available")

	_, err = m.UpdateTopic(ctx, taken)
	require.True(t, cerrors.IsAlreadyExists(err), "update: %v", err)

	info, err := m.GetTopic(ctx, "SHARED")
	require.NoError(t, err)
	assert.Equal(t, "Shared", info.Name)
	assert.Equal(t, "rg-1", info.Scope.ResourceGroup)
	assert.Empty(t, info.Tags)

	_, err = m.UpdateTopic(ctx, driver.TopicConfig{Name: "shared", Scope: inGroup("rg-1"), Region: "East US"})
	require.True(t, cerrors.IsFailedPrecondition(err), "region change: %v", err)

	_, err = m.UpdateTopic(ctx, driver.TopicConfig{Name: "shared", Scope: inGroup("rg-1"), Region: "West US"})
	require.NoError(t, err)
}

func TestDefaultRulesCreatedWithResource(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	createTestTopic(t, m, "ns1")
	createTestTopic(t, m, "ns1/hub1")

	rules, err := m.ListSASRules(ctx, "ns1")
	require.NoError(t, err)
	require.Len(t, rules, 1)
	assert.ElementsMatch(t, []string{"Listen", "Manage", "Send"}, rules["RootManageSharedAccessKey"].Rights)

	rules, err = m.ListSASRules(ctx, "ns1/hub1")
	require.NoError(t, err)
	require.Len(t, rules, 2)
	assert.Equal(t, []string{"Listen"}, rules["DefaultListenSharedAccessSignature"].Rights)
	assert.NotEmpty(t, rules["DefaultFullSharedAccessSignature"].PrimaryKey)
}

func TestDeleteNamespaceRemovesChildren(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	build := func() {
		createTestTopic(t, m, "ns1")
		createTestTopic(t, m, "ns1/hub1")
	}

	build()
	createTestTopic(t, m, "ns10")

	_, err := m.PutSASRule(ctx, "ns1", "mine", driver.AzureSASRule{Rights: []string{"Send"}})
	require.NoError(t, err)
	require.NoError(t, m.SetNamespaceMeta(ctx, "ns1", driver.AzureNamespaceMeta{SKU: "Standard"}))
	require.NoError(t, m.SetPnsCredentials(ctx, "ns1/hub1", `{"gcmCredential":{}}`))
	_, err = m.CreateRegistration(ctx, "ns1/hub1", driver.AzureRegistration{Platform: "gcm"})
	require.NoError(t, err)

	require.NoError(t, m.DeleteTopic(ctx, "NS1"))

	_, err = m.GetTopic(ctx, "ns1/hub1")
	require.True(t, cerrors.IsNotFound(err))
	_, err = m.GetTopic(ctx, "ns10")
	require.NoError(t, err)

	// A namespace created again under the same name starts clean.
	build()

	_, err = m.GetSASRule(ctx, "ns1", "mine")
	require.True(t, cerrors.IsNotFound(err))

	meta, err := m.GetNamespaceMeta(ctx, "ns1")
	require.NoError(t, err)
	assert.Empty(t, meta.SKU)

	creds, err := m.GetPnsCredentials(ctx, "ns1/hub1")
	require.NoError(t, err)
	assert.Empty(t, creds)

	regs, err := m.ListRegistrations(ctx, "ns1/hub1")
	require.NoError(t, err)
	assert.Empty(t, regs)
}

// TestConcurrentTopicLifecycle races creates, updates, reads and deletes. Run
// with -race. A name must never get two owners and no hub may outlive its
// namespace.
func TestConcurrentTopicLifecycle(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		created int
	)

	for i := range 8 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			sc := inGroup(fmt.Sprintf("rg-%d", i))
			if _, err := m.CreateTopic(ctx, driver.TopicConfig{Name: "one", Scope: sc}); err == nil {
				mu.Lock()
				created++
				mu.Unlock()
			}

			_, _ = m.CreateTopic(ctx, driver.TopicConfig{Name: "gone"})
			_, _ = m.CreateTopic(ctx, driver.TopicConfig{Name: fmt.Sprintf("gone/hub%d", i)})
			_, _ = m.UpdateTopic(ctx, driver.TopicConfig{Name: "one", Tags: map[string]string{"i": sc.ResourceGroup}})
			_, _ = m.GetTopic(ctx, "one")
			_, _ = m.PutSASRule(ctx, "one", "rule", driver.AzureSASRule{Rights: []string{"Send"}})
			_, _ = m.ListTopics(ctx, scope.Scope{})
			_, _ = snapshottest.Take(ctx, m, snapshot.Options{})
			_ = m.DeleteTopic(ctx, "gone")
		}()
	}

	wg.Wait()

	assert.Equal(t, 1, created)

	_ = m.DeleteTopic(ctx, "gone")

	topics, err := m.ListTopics(ctx, scope.Scope{})
	require.NoError(t, err)
	require.Len(t, topics, 1)
	assert.Equal(t, "one", topics[0].Name)
}
