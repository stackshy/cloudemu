package notificationhubs

import (
	"bytes"
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/notification/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSnapshotRestoreRoundTrip proves the Notification Hubs mock serializes its
// entire state and restores it into a fresh mock identity-preservingly.
func TestSnapshotRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()

	src := newTestMock()

	_, err := src.CreateTopic(ctx, driver.TopicConfig{Name: "hub"})
	require.NoError(t, err)

	_, err = src.Subscribe(ctx, driver.SubscriptionConfig{
		TopicID: "hub", Protocol: "https", Endpoint: "https://example.com/hook",
	})
	require.NoError(t, err)

	_, err = src.Publish(ctx, driver.PublishInput{TopicID: "hub", Message: "ping"})
	require.NoError(t, err)

	data, err := src.Snapshot(ctx, true)
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	data2, err := dst.Snapshot(ctx, true)
	require.NoError(t, err)

	if !bytes.Equal(data, data2) {
		t.Fatalf("snapshot not stable across restore:\n first=%s\nsecond=%s", data, data2)
	}

	topic, err := dst.GetTopic(ctx, "hub")
	require.NoError(t, err)
	require.NotNil(t, topic)

	subs, err := dst.ListSubscriptions(ctx, "hub")
	require.NoError(t, err)
	assert.Len(t, subs, 1)
}

// TestSnapshotEmpty confirms a fresh mock snapshots and restores without error.
func TestSnapshotEmpty(t *testing.T) {
	ctx := context.Background()

	src := newTestMock()

	data, err := src.Snapshot(ctx, false)
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	data2, err := dst.Snapshot(ctx, false)
	require.NoError(t, err)

	assert.True(t, bytes.Equal(data, data2))
}

// TestRestoreReplacesState confirms that state the snapshot does not have is
// cleared.
func TestRestoreReplacesState(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	createTestTopic(t, m, "ns1")
	createTestTopic(t, m, "ns1/hub1")
	require.NoError(t, m.SetPnsCredentials(ctx, "ns1/hub1", `{"gcmCredential":{}}`))
	_, err := m.CreateRegistration(ctx, "ns1/hub1", driver.AzureRegistration{Platform: "gcm"})
	require.NoError(t, err)

	require.NoError(t, m.Restore(ctx, []byte(`{}`)))

	assert.Zero(t, m.topics.Len())
	assert.Zero(t, m.sasRules.Len())
	assert.Zero(t, m.registrations.Len())
	assert.Zero(t, m.pnsCreds.Len())
}

// TestRestoreOlderSnapshot loads a snapshot taken when keys kept the caller's
// casing and default rules were not stored.
func TestRestoreOlderSnapshot(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	old := `{"topics":{"MyNs":{"info":{"Name":"MyNs"}},"MyNs/Hub1":{"info":{"Name":"MyNs/Hub1"}}},` +
		`"nsMeta":{"MyNs":{"SKU":"Standard"}},` +
		`"sasRules":{"MyNs\u0000Sender":{"Rights":["Send"],"PrimaryKey":"p1","SecondaryKey":"s1"}},` +
		`"pnsCreds":{"MyNs/Hub1":"{}"}}`
	require.NoError(t, m.Restore(ctx, []byte(old)))

	info, err := m.GetTopic(ctx, "myns/hub1")
	require.NoError(t, err)
	assert.Equal(t, "MyNs/Hub1", info.Name)

	meta, err := m.GetNamespaceMeta(ctx, "MyNs")
	require.NoError(t, err)
	assert.Equal(t, "Standard", meta.SKU)

	rule, err := m.GetSASRule(ctx, "MyNs", "Sender")
	require.NoError(t, err)
	assert.Equal(t, "p1", rule.PrimaryKey)

	_, err = m.GetSASRule(ctx, "MyNs", "RootManageSharedAccessKey")
	require.NoError(t, err)

	// A default rule deleted after the upgrade stays deleted.
	require.NoError(t, m.DeleteSASRule(ctx, "MyNs", "RootManageSharedAccessKey"))

	data, err := m.Snapshot(ctx, false)
	require.NoError(t, err)

	again := newTestMock()
	require.NoError(t, again.Restore(ctx, data))
	_, err = again.GetSASRule(ctx, "MyNs", "RootManageSharedAccessKey")
	require.Error(t, err)
}

// TestRestoreHubWithoutNamespace loads hubs that an older version accepted
// without their namespace, or in another resource group than it.
func TestRestoreHubWithoutNamespace(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	old := `{"topics":{` +
		`"Lost/hub1":{"info":{"Name":"Lost/hub1","Region":"westus","Scope":{"Subscription":"s1","ResourceGroup":"rg1"}}},` +
		`"ns":{"info":{"Name":"ns","Scope":{"Subscription":"s1","ResourceGroup":"rg1"}}},` +
		`"ns/hub2":{"info":{"Name":"ns/hub2","Scope":{"Subscription":"s1","ResourceGroup":"rg2"}}}}}`
	require.NoError(t, m.Restore(ctx, []byte(old)))

	ns, err := m.GetTopic(ctx, "lost")
	require.NoError(t, err)
	assert.Equal(t, "Lost", ns.Name)
	assert.Equal(t, "westus", ns.Region)
	assert.Equal(t, "rg1", ns.Scope.ResourceGroup)
	assert.Contains(t, ns.ResourceID, "/resourceGroups/rg1/providers/Microsoft.NotificationHubs/namespaces/Lost")

	_, err = m.GetSASRule(ctx, "lost", "RootManageSharedAccessKey")
	require.NoError(t, err)

	moved, err := m.GetTopic(ctx, "ns/hub2")
	require.NoError(t, err)
	assert.Equal(t, "rg1", moved.Scope.ResourceGroup)
	assert.Contains(t, moved.ResourceID, "/resourceGroups/rg1/")

	inRG2, err := m.ListTopics(ctx, scope.Scope{Subscription: "s1", ResourceGroup: "rg2"})
	require.NoError(t, err)
	assert.Empty(t, inRG2)

	// The namespace counts as existing: its name is taken and a delete removes its hub.
	_, err = m.CreateTopic(ctx, driver.TopicConfig{Name: "lost", Scope: scope.Scope{Subscription: "s1", ResourceGroup: "rg2"}})
	require.Error(t, err)
	require.NoError(t, m.DeleteTopic(ctx, "lost"))
	_, err = m.GetTopic(ctx, "lost/hub1")
	require.Error(t, err)
}

// TestRestoreHubsWithTheSameName loads two hubs whose names differ only in case,
// from two resource groups. One hub is left, with its own credentials, in the
// namespace that is kept.
func TestRestoreHubsWithTheSameName(t *testing.T) {
	ctx := context.Background()

	hub := func(name, rg string) string {
		return `"` + name + `":{"info":{"Name":"` + name + `","Scope":{"Subscription":"s1","ResourceGroup":"` + rg + `"}}}`
	}
	creds := `},"pnsCreds":{"NS/hub":"from rg1","ns/hub":"from rg2"}}`

	for name, tc := range map[string]struct{ topics, wantRG string }{
		"no namespace":        {hub("NS/hub", "rg1") + "," + hub("ns/hub", "rg2"), "rg2"},
		"two namespaces":      {hub("NS", "rg1") + "," + hub("NS/hub", "rg1") + "," + hub("ns", "rg2") + "," + hub("ns/hub", "rg2"), "rg2"},
		"namespace elsewhere": {hub("NS", "rg1") + "," + hub("NS/hub", "rg1") + "," + hub("ns/hub", "rg2"), "rg1"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestMock()
			require.NoError(t, m.Restore(ctx, []byte(`{"topics":{`+tc.topics+creds)))

			all, err := m.ListTopics(ctx, scope.Scope{})
			require.NoError(t, err)
			require.Len(t, all, 2, "one namespace and one hub")

			for _, topic := range all {
				assert.Equal(t, tc.wantRG, topic.Scope.ResourceGroup, topic.Name)
			}

			got, err := m.GetTopic(ctx, "ns/hub")
			require.NoError(t, err)
			assert.Equal(t, "ns/hub", got.Name)

			pns, err := m.GetPnsCredentials(ctx, "ns/hub")
			require.NoError(t, err)
			assert.Equal(t, "from rg2", pns)
		})
	}
}
