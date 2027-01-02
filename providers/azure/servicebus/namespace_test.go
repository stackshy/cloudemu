package servicebus

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var testNS = driver.AzureNamespaceRef{Subscription: "sub-1", ResourceGroup: "rg-1", Name: "orders-ns"} //nolint:gochecknoglobals // test fixture

func putNamespace(t *testing.T, m *Mock, sku string) {
	t.Helper()

	_, _, err := m.PutNamespace(context.Background(), testNS, &driver.AzureNamespaceInput{SKU: &driver.AzureNamespaceSKU{Name: sku}})
	require.NoError(t, err)
}

// putTopicTree creates topic "events" with subscription "eu", whose only rule
// takes messages labeled eu, and subscription "all".
func putTopicTree(t *testing.T, m *Mock) *driver.AzureSubscriptionRef {
	t.Helper()

	ctx := context.Background()
	_, err := m.PutTopic(ctx, testNS, "events", &driver.AzureTopicSettings{})
	require.NoError(t, err)

	for _, name := range []string{"all", "eu"} {
		_, err = m.PutSubscription(ctx, testNS, "events", name, &driver.AzureSubscriptionSettings{})
		require.NoError(t, err)
	}

	sub := &driver.AzureSubscriptionRef{Namespace: testNS, Topic: "events", Name: "eu"}
	_, err = m.PutRule(ctx, sub, "only-eu", &driver.AzureRuleSettings{SQLFilter: &driver.AzureSQLExpression{Expression: "sys.Label = 'eu'"}})
	require.NoError(t, err)

	existed, err := m.DeleteRule(ctx, sub, "$Default")
	require.NoError(t, err)
	assert.True(t, existed)

	return sub
}

func receiveBodies(t *testing.T, m *Mock, url string) []string {
	t.Helper()

	msgs, err := m.ReceiveMessages(context.Background(), driver.ReceiveMessageInput{QueueURL: url, MaxMessages: 10})
	require.NoError(t, err)

	var out []string
	for i := range msgs {
		out = append(out, msgs[i].Body)
	}

	return out
}

// TestServiceBusNamespaceSnapshot saves a namespace with every kind of child
// and restores it into a new mock: settings, keys and rules come back, and the
// queue and the topic still reach their messages.
func TestServiceBusNamespaceSnapshot(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()

	_, created, err := src.PutNamespace(ctx, testNS, &driver.AzureNamespaceInput{
		Location: "westus", Tags: map[string]string{"env": "prod"},
		SKU:      &driver.AzureNamespaceSKU{Name: "premium", Capacity: ptrOf(2)},
		Settings: driver.AzureNamespaceSettings{MinimumTLSVersion: "1.1", DisableLocalAuth: ptrOf(true)},
	})
	require.NoError(t, err)
	assert.True(t, created)

	_, err = src.SetNetworkRuleSet(ctx, testNS, &driver.AzureNetworkRuleSet{
		DefaultAction: "Deny", IPRules: []driver.AzureNetworkIPRule{{IPMask: "10.0.0.0/8", Action: "Allow"}},
		VirtualNetworkRules: []json.RawMessage{json.RawMessage(`{"ignoreMissingVnetServiceEndpoint":true}`)},
	})
	require.NoError(t, err)

	q, err := src.PutNamespaceQueue(ctx, testNS, "q", &driver.AzureQueueSettings{MaxDeliveryCount: 4})
	require.NoError(t, err)

	_, err = src.SendMessage(ctx, driver.SendMessageInput{QueueURL: q.URL, Body: "kept"})
	require.NoError(t, err)

	sub := putTopicTree(t, src)
	scope := &driver.AzureAuthorizationScope{Namespace: testNS, Queue: "q"}
	_, err = src.PutAuthorizationRule(ctx, scope, "listener", []string{"Listen"})
	require.NoError(t, err)

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst, _ := newTestMock()
	_, _, err = dst.PutNamespace(ctx, driver.AzureNamespaceRef{Name: "replaced"}, &driver.AzureNamespaceInput{})
	require.NoError(t, err)
	require.NoError(t, dst.Restore(ctx, seg))
	assert.False(t, dst.HasNamespace("replaced"), "restore replaces the namespaces")

	reads := map[string]func(m *Mock) (any, error){
		"namespace":    func(m *Mock) (any, error) { return m.GetNamespace(ctx, testNS) },
		"queue":        func(m *Mock) (any, error) { return m.GetNamespaceQueue(ctx, testNS, "q") },
		"topic":        func(m *Mock) (any, error) { return m.GetTopic(ctx, testNS, "events") },
		"subscription": func(m *Mock) (any, error) { return m.ListSubscriptions(ctx, testNS, "events") },
		"rules":        func(m *Mock) (any, error) { return m.ListRules(ctx, sub) },
		"queue keys":   func(m *Mock) (any, error) { return m.ListAuthorizationRules(ctx, scope) },
		"root keys": func(m *Mock) (any, error) {
			return m.ListAuthorizationRules(ctx, &driver.AzureAuthorizationScope{Namespace: testNS})
		},
	}

	for name, read := range reads {
		want, err := read(src)
		require.NoError(t, err, name)

		got, err := read(dst)
		require.NoError(t, err, name)
		assert.Equal(t, want, got, name)
	}

	assert.Equal(t, []string{"kept"}, receiveBodies(t, dst, q.URL))

	require.NoError(t, dst.PublishToTopic(ctx, testNS.Name, "events", &driver.SendMessageInput{
		Body: "us", SystemProperties: map[string]string{"Label": "us"},
	}))

	for name, want := range map[string][]string{"all": {"us"}, "eu": nil} {
		s, err := dst.GetSubscription(ctx, testNS, "events", name)
		require.NoError(t, err)
		assert.Equal(t, want, receiveBodies(t, dst, s.URL), name)
	}
}

// TestRestoreNamespaceWithoutChildMaps checks a namespace whose collections are
// absent from the snapshot still takes new children.
func TestRestoreNamespaceWithoutChildMaps(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	require.NoError(t, m.Restore(ctx, snapshot.Segment{State: []byte(`{"namespaces":{
		"bare-ns":{"Name":"bare-ns","Subscription":"sub-1","ResourceGroup":"rg-1"},
		"orders-ns":{"Name":"orders-ns","Subscription":"sub-1","ResourceGroup":"rg-1","SKU":{"Name":"Standard"},
			"Queues":{"q0":{}},"Topics":{"t0":{"Subs":{"s0":{}}},"t1":{}}}}}`)}))

	bare := testNS
	bare.Name = "bare-ns"

	_, err := m.PutNamespaceQueue(ctx, bare, "q", &driver.AzureQueueSettings{})
	require.NoError(t, err)
	_, err = m.PutTopic(ctx, bare, "t", &driver.AzureTopicSettings{})
	require.NoError(t, err)
	_, err = m.PutSubscription(ctx, testNS, "t1", "new", &driver.AzureSubscriptionSettings{})
	require.NoError(t, err)
	_, err = m.PutRule(ctx, &driver.AzureSubscriptionRef{Namespace: testNS, Topic: "t0", Name: "s0"}, "r", &driver.AzureRuleSettings{})
	require.NoError(t, err)

	for _, scope := range []driver.AzureAuthorizationScope{
		{Namespace: testNS}, {Namespace: testNS, Queue: "q0"}, {Namespace: testNS, Topic: "t0"},
	} {
		_, err = m.PutAuthorizationRule(ctx, &scope, "a", []string{"Listen"})
		require.NoError(t, err)
	}
}

func TestNamespaceLifecycle(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()

	ns, created, err := m.PutNamespace(ctx, testNS, &driver.AzureNamespaceInput{Tags: map[string]string{"a": "1"}})
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, "eastus", ns.Location)
	assert.Equal(t, driver.AzureNamespaceSKU{Name: "Standard", Tier: "Standard"}, ns.SKU)
	assert.Equal(t, driver.AzureNamespaceSettings{
		MinimumTLSVersion: "1.2", PublicNetworkAccess: "Enabled", DisableLocalAuth: ptrOf(false), ZoneRedundant: ptrOf(false),
	}, ns.Settings)
	assert.Equal(t, clk.Now(), ns.CreatedAt)

	// A returned value is a copy.
	ns.Tags["a"] = "changed"
	*ns.Settings.DisableLocalAuth = true

	clk.Advance(time.Hour)

	ns, err = m.UpdateNamespace(ctx, testNS, &driver.AzureNamespaceInput{Settings: driver.AzureNamespaceSettings{MinimumTLSVersion: "1.0"}})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"a": "1"}, ns.Tags)
	assert.False(t, *ns.Settings.DisableLocalAuth)
	assert.Equal(t, "1.0", ns.Settings.MinimumTLSVersion)
	assert.Equal(t, clk.Now(), ns.UpdatedAt)
	assert.Equal(t, clk.Now().Add(-time.Hour), ns.CreatedAt)

	// Names are global and case-insensitive; the owner scope is too.
	upper := driver.AzureNamespaceRef{Subscription: "SUB-1", ResourceGroup: "RG-1", Name: "Orders-NS"}
	_, created, err = m.PutNamespace(ctx, upper, &driver.AzureNamespaceInput{})
	require.NoError(t, err)
	assert.False(t, created)

	other := testNS
	other.ResourceGroup = "rg-2"
	_, _, err = m.PutNamespace(ctx, other, &driver.AzureNamespaceInput{})
	assert.True(t, cerrors.IsAlreadyExists(err), "%v", err)
	_, err = m.GetNamespace(ctx, other)
	assert.EqualError(t, err, cerrors.New(cerrors.NotFound, "namespace not found: orders-ns").Error())
	_, err = m.UpdateNamespace(ctx, other, &driver.AzureNamespaceInput{})
	assert.True(t, cerrors.IsNotFound(err))

	existed, err := m.DeleteNamespace(ctx, other)
	require.NoError(t, err)
	assert.False(t, existed)

	for name, want := range map[string]string{"orders-NS": "NameInUse", "x": "InvalidName", "free-name": "None"} {
		got, err := m.CheckNamespaceName(ctx, name)
		require.NoError(t, err)
		assert.Equal(t, want, got.Reason)
		assert.Equal(t, want == "None", got.Available)
	}

	existed, err = m.DeleteNamespace(ctx, testNS)
	require.NoError(t, err)
	assert.True(t, existed)
}

func TestPremiumNamespacePartitions(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	for _, tt := range []struct{ in, want *int }{{nil, ptrOf(1)}, {ptrOf(4), ptrOf(4)}} {
		ref := testNS
		ref.Name = fmt.Sprintf("premium-%d", *tt.want)

		ns, _, err := m.PutNamespace(ctx, ref, &driver.AzureNamespaceInput{
			SKU: &driver.AzureNamespaceSKU{Name: "Premium"}, Settings: driver.AzureNamespaceSettings{PremiumMessagingPartitions: tt.in},
		})
		require.NoError(t, err)
		assert.Equal(t, tt.want, ns.Settings.PremiumMessagingPartitions)
	}
}

func TestNamespaceRejectsBadInput(t *testing.T) {
	ctx := context.Background()

	for name, in := range map[string]driver.AzureNamespaceInput{
		"sku":                {SKU: &driver.AzureNamespaceSKU{Name: "Gold"}},
		"tier":               {SKU: &driver.AzureNamespaceSKU{Name: "Basic", Tier: "Gold"}},
		"capacity":           {SKU: &driver.AzureNamespaceSKU{Name: "Premium", Capacity: ptrOf(3)}},
		"tls":                {Settings: driver.AzureNamespaceSettings{MinimumTLSVersion: "1.3"}},
		"public access":      {Settings: driver.AzureNamespaceSettings{PublicNetworkAccess: "Maybe"}},
		"standard partition": {Settings: driver.AzureNamespaceSettings{PremiumMessagingPartitions: ptrOf(2)}},
		"premium partition": {
			SKU: &driver.AzureNamespaceSKU{Name: "Premium"}, Settings: driver.AzureNamespaceSettings{PremiumMessagingPartitions: ptrOf(3)},
		},
	} {
		m, _ := newTestMock()
		_, _, err := m.PutNamespace(ctx, testNS, &in)
		assert.True(t, cerrors.IsInvalidArgument(err), "%s: %v", name, err)
	}

	m, _ := newTestMock()
	putNamespace(t, m, "Standard")

	_, _, err := m.PutNamespace(ctx, testNS, &driver.AzureNamespaceInput{SKU: &driver.AzureNamespaceSKU{Name: "Premium"}})
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)

	bad := testNS
	bad.Name = "orders-sbx"
	_, _, err = m.PutNamespace(ctx, bad, &driver.AzureNamespaceInput{})
	assert.NoError(t, err)

	bad.Name = "queues-sb"
	_, _, err = m.PutNamespace(ctx, bad, &driver.AzureNamespaceInput{})
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)
}

func TestNamespaceKeepsItsLocation(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, _, err := m.PutNamespace(ctx, testNS, &driver.AzureNamespaceInput{Location: "westus"})
	require.NoError(t, err)

	moved := &driver.AzureNamespaceInput{Location: "eastus", Tags: map[string]string{"a": "1"}}
	_, _, err = m.PutNamespace(ctx, testNS, moved)
	assert.True(t, cerrors.IsFailedPrecondition(err), "PUT: %v", err)
	_, err = m.UpdateNamespace(ctx, testNS, moved)
	assert.True(t, cerrors.IsFailedPrecondition(err), "PATCH: %v", err)

	ns, err := m.GetNamespace(ctx, testNS)
	require.NoError(t, err)
	assert.Equal(t, "westus", ns.Location)
	assert.Empty(t, ns.Tags)

	for _, same := range []string{"", "West US"} {
		ns, _, err = m.PutNamespace(ctx, testNS, &driver.AzureNamespaceInput{Location: same})
		require.NoError(t, err, "PUT with location %q", same)
		assert.Equal(t, "westus", ns.Location)

		ns, err = m.UpdateNamespace(ctx, testNS, &driver.AzureNamespaceInput{Location: same})
		require.NoError(t, err, "PATCH with location %q", same)
		assert.Equal(t, "westus", ns.Location)
	}
}

// TestNamespaceDeletesDropMessageStores checks every delete above a queue or a
// subscription also drops its message stores.
func TestNamespaceDeletesDropMessageStores(t *testing.T) {
	ctx := context.Background()

	deletes := map[string]func(m *Mock) error{
		"namespace": func(m *Mock) error { _, err := m.DeleteNamespace(ctx, testNS); return err },
		"group":     func(m *Mock) error { return m.Purge(ctx, scope.Scope{Subscription: "SUB-1", ResourceGroup: "RG-1"}) },
		"children": func(m *Mock) error {
			if _, err := m.DeleteNamespaceQueue(ctx, testNS, "q"); err != nil {
				return err
			}

			if _, err := m.DeleteSubscription(ctx, testNS, "events", "eu"); err != nil {
				return err
			}

			_, err := m.DeleteTopic(ctx, testNS, "events")

			return err
		},
	}

	for name, del := range deletes {
		m, _ := newTestMock()
		putNamespace(t, m, "Standard")

		_, err := m.PutNamespaceQueue(ctx, testNS, "q", &driver.AzureQueueSettings{})
		require.NoError(t, err)
		putTopicTree(t, m)

		queues, err := m.ListQueues(ctx, "")
		require.NoError(t, err)
		assert.Len(t, queues, 6, name)

		require.NoError(t, m.Purge(ctx, scope.Scope{Subscription: "sub-1", ResourceGroup: "other"}))
		require.NoError(t, del(m))

		queues, err = m.ListQueues(ctx, "")
		require.NoError(t, err)
		assert.Empty(t, queues, name)
	}
}

func TestChildrenNeedTheirParent(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	sub := &driver.AzureSubscriptionRef{Namespace: testNS, Topic: "t", Name: "s"}
	scope := &driver.AzureAuthorizationScope{Namespace: testNS, Topic: "t"}

	check := func(want string, calls ...func() error) {
		t.Helper()

		for i, call := range calls {
			err := call()
			assert.True(t, cerrors.IsNotFound(err), "%s %d: %v", want, i, err)
			assert.Equal(t, want, cerrors.Message(err))
		}
	}

	check("namespace not found: orders-ns",
		func() error { _, err := m.ListNamespaceQueues(ctx, testNS); return err },
		func() error { _, err := m.GetNamespaceQueue(ctx, testNS, "q"); return err },
		func() error { _, err := m.DeleteNamespaceQueue(ctx, testNS, "q"); return err },
		func() error { _, err := m.PutTopic(ctx, testNS, "t", &driver.AzureTopicSettings{}); return err },
		func() error { _, err := m.GetTopic(ctx, testNS, "t"); return err },
		func() error { _, err := m.ListTopics(ctx, testNS); return err },
		func() error {
			_, err := m.SetNetworkRuleSet(ctx, testNS, &driver.AzureNetworkRuleSet{})
			return err
		},
	)

	for range 2 { // without the namespace, then without the topic
		check("topic not found: t",
			func() error { _, err := m.ListSubscriptions(ctx, testNS, "t"); return err },
			func() error { _, err := m.DeleteSubscription(ctx, testNS, "t", "s"); return err },
			func() error {
				_, err := m.PutSubscription(ctx, testNS, "t", "s", &driver.AzureSubscriptionSettings{})
				return err
			},
			func() error { return m.PublishToTopic(ctx, "", "t", &driver.SendMessageInput{}) },
		)
		check("subscription not found: s",
			func() error { _, err := m.GetSubscription(ctx, testNS, "t", "s"); return err },
			func() error { _, err := m.PutRule(ctx, sub, "r", &driver.AzureRuleSettings{}); return err },
			func() error { _, err := m.GetRule(ctx, sub, "r"); return err },
			func() error { _, err := m.ListRules(ctx, sub); return err },
			func() error { _, err := m.DeleteRule(ctx, sub, "r"); return err },
		)
		check("authorization rule scope not found",
			func() error { _, err := m.PutAuthorizationRule(ctx, scope, "a", []string{"Send"}); return err },
			func() error { _, err := m.ListAuthorizationRules(ctx, scope); return err },
			func() error { _, err := m.DeleteAuthorizationRule(ctx, scope, "a"); return err },
		)

		if !m.HasNamespace(testNS.Name) {
			putNamespace(t, m, "Standard")
		}
	}

	check("queue not found: q", func() error { _, err := m.GetNamespaceQueue(ctx, testNS, "q"); return err })
	check("topic not found: t", func() error { _, err := m.GetTopic(ctx, testNS, "t"); return err })
}

// TestConcurrentNamespaceWrites runs writers of one namespace against readers,
// publishers and snapshots: no write is lost, and -race sees no shared value
// change under a reader.
func TestConcurrentNamespaceWrites(t *testing.T) {
	const writers = 8

	ctx := context.Background()
	m, _ := newTestMock()
	putNamespace(t, m, "Standard")
	putTopicTree(t, m)

	var wg sync.WaitGroup

	for i := range writers {
		wg.Go(func() {
			name := fmt.Sprintf("q%d", i)
			_, err := m.PutNamespaceQueue(ctx, testNS, name, &driver.AzureQueueSettings{})
			assert.NoError(t, err)
			_, err = m.PutAuthorizationRule(ctx, &driver.AzureAuthorizationScope{Namespace: testNS, Queue: name}, "a", []string{"Send"})
			assert.NoError(t, err)
			_, err = m.PutRule(ctx, &driver.AzureSubscriptionRef{Namespace: testNS, Topic: "events", Name: "eu"}, name, &driver.AzureRuleSettings{})
			assert.NoError(t, err)
		})
		wg.Go(func() {
			ns, err := m.GetNamespace(ctx, testNS)
			assert.NoError(t, err)
			assert.Equal(t, "eastus", ns.Location)
			_, err = m.ListNamespaceQueues(ctx, testNS)
			assert.NoError(t, err)
			assert.NoError(t, m.PublishToTopic(ctx, "", "events", &driver.SendMessageInput{Body: "x"}))
			_, err = snapshottest.Take(ctx, m, snapshot.Options{})
			assert.NoError(t, err)
		})
	}

	wg.Wait()

	queues, err := m.ListNamespaceQueues(ctx, testNS)
	require.NoError(t, err)
	assert.Len(t, queues, writers)

	rules, err := m.ListRules(ctx, &driver.AzureSubscriptionRef{Namespace: testNS, Topic: "events", Name: "eu"})
	require.NoError(t, err)
	assert.Len(t, rules, writers+1)

	assert.True(t, strings.HasSuffix(queues[0].URL, "/orders-ns/q0"), queues[0].URL)
}
