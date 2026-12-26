package eventhub

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/eventhub/driver"
)

// TestEventHubSnapshot checks a namespace with its event hub, consumer group,
// rules, keys, network rule set and times reads the same after a restore into
// a mock whose clock is somewhere else.
func TestEventHubSnapshot(t *testing.T) {
	ctx := context.Background()
	src, clk := newHub(t)
	nsRule := driver.RuleOwner{Namespace: nsRef}
	hubRule := driver.RuleOwner{Namespace: nsRef, Hub: hub.Name}

	clk.Advance(time.Hour)

	_, err := src.CreateOrUpdateConsumerGroup(ctx, hub, "workers", "team-a")
	requireNoError(t, err)

	for _, owner := range []driver.RuleOwner{nsRule, hubRule} {
		_, err = src.CreateOrUpdateAuthorizationRule(ctx, owner, "send", []string{"Send"})
		requireNoError(t, err)
	}

	_, err = src.PutNetworkRuleSet(ctx, nsRef, &driver.NetworkRuleSet{
		DefaultAction: "Deny", PublicNetworkAccess: "Enabled",
		VirtualNetworkRules: []json.RawMessage{json.RawMessage(`{"subnet":{"id":"s"}}`)},
		IPRules:             []driver.IPRule{{IPMask: "10.0.0.0/8", Action: "Allow"}},
	})
	requireNoError(t, err)

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	requireNoError(t, err)

	dst, dstClock := newMock()
	dstClock.Advance(24 * time.Hour)
	requireNoError(t, dst.Restore(ctx, seg))

	for name, read := range map[string]func(*Mock) (any, error){
		"namespace":        func(m *Mock) (any, error) { return m.GetNamespace(ctx, nsRef) },
		"event hubs":       func(m *Mock) (any, error) { return m.ListEventHubs(ctx, nsRef) },
		"consumer groups":  func(m *Mock) (any, error) { return m.ListConsumerGroups(ctx, hub) },
		"namespace rules":  func(m *Mock) (any, error) { return m.ListAuthorizationRules(ctx, nsRule) },
		"event hub rules":  func(m *Mock) (any, error) { return m.ListAuthorizationRules(ctx, hubRule) },
		"root keys":        func(m *Mock) (any, error) { return m.ListKeys(ctx, nsRule, rootRuleName) },
		"event hub keys":   func(m *Mock) (any, error) { return m.ListKeys(ctx, hubRule, "send") },
		"network rule set": func(m *Mock) (any, error) { return m.GetNetworkRuleSet(ctx, nsRef) },
	} {
		want, err := read(src)
		requireNoError(t, err)

		got, err := read(dst)
		requireNoError(t, err)
		assertEqual(t, name+" after restore", got, want)
	}

	ns, err := dst.GetNamespace(ctx, nsRef)
	requireNoError(t, err)
	assertEqual(t, "createdAt", ns.CreatedAt, start)
}

// TestRestoreWithoutChildMaps checks a namespace whose collections the
// snapshot leaves out still takes new children, and broken state is an error.
func TestRestoreWithoutChildMaps(t *testing.T) {
	ctx := context.Background()
	m, _ := newMock()

	requireNoError(t, m.Restore(ctx, snapshot.Segment{}))
	requireNoError(t, m.Restore(ctx, snapshot.Segment{State: json.RawMessage(`{"orders-ns":{
		"namespace":{"subscription":"sub","resourceGroup":"rg","name":"orders-ns","sku":{"name":"Standard","tier":"Standard"}},
		"hubs":{"orders":{"hub":{"name":"orders"}}}}}`)}))

	_, err := m.CreateOrUpdateEventHub(ctx, nsRef, "new", driver.HubInput{})
	requireNoError(t, err)

	_, err = m.CreateOrUpdateConsumerGroup(ctx, hub, "g", "")
	requireNoError(t, err)

	for _, owner := range []driver.RuleOwner{{Namespace: nsRef}, {Namespace: nsRef, Hub: hub.Name}} {
		_, err = m.CreateOrUpdateAuthorizationRule(ctx, owner, "r", []string{"Listen"})
		requireNoError(t, err)
	}

	if err := m.Restore(ctx, snapshot.Segment{State: json.RawMessage(`{`)}); err == nil {
		t.Error("restore of broken state succeeded, want an error")
	}
}
