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

// Old snapshots used the original spelling for child map keys. Restoring one
// must keep its resource names and allow every child to be addressed by case.
func TestRestoreLegacyNameCasing(t *testing.T) {
	ctx := context.Background()
	m, _ := newMock()
	seg := snapshot.Segment{State: json.RawMessage(`{"orders-ns":{
		"namespace":{"subscription":"sub","resourceGroup":"rg","name":"orders-ns","sku":{"name":"Standard","tier":"Standard"}},
		"hubs":{"MixedHub":{"hub":{"name":"MixedHub"},
			"consumerGroups":{"$Default":{"name":"$Default"},"MixedGroup":{"name":"MixedGroup","userMetadata":"old"}},
			"rules":{"MixedRule":{"rule":{"name":"MixedRule","rights":["Send"]},"primaryKey":"sample-primary"}}}},
		"rules":{"RootManageSharedAccessKey":{"rule":{"name":"RootManageSharedAccessKey","rights":["Manage"]}}}}}`)}
	requireNoError(t, m.Restore(ctx, seg))

	h, err := m.GetEventHub(ctx, nsRef, "MIXEDHUB")
	requireNoError(t, err)
	assertEqual(t, "restored hub", h.Name, "MixedHub")

	hubRef := driver.HubRef{Namespace: nsRef, Name: "mixedhub"}
	group, err := m.GetConsumerGroup(ctx, hubRef, "MIXEDGROUP")
	requireNoError(t, err)
	assertEqual(t, "restored metadata", group.UserMetadata, "old")

	root, err := m.GetAuthorizationRule(ctx, driver.RuleOwner{Namespace: nsRef}, "rootmanagesharedaccesskey")
	requireNoError(t, err)
	assertEqual(t, "restored root rule", root.Name, rootRuleName)

	owner := driver.RuleOwner{Namespace: nsRef, Hub: "MIXEDHUB"}
	rule, err := m.GetAuthorizationRule(ctx, owner, "mixedrule")
	requireNoError(t, err)
	assertEqual(t, "restored rule spelling", rule.Name, "MixedRule")
	keys, err := m.ListKeys(ctx, owner, "mixedrule")
	requireNoError(t, err)
	assertEqual(t, "restored key", keys.PrimaryKey, "sample-primary")

	updated, err := m.CreateOrUpdateConsumerGroup(ctx, hubRef, "mixedgroup", "new")
	requireNoError(t, err)
	assertEqual(t, "updated group spelling", updated.Name, "MixedGroup")

	hubs, err := m.ListEventHubs(ctx, nsRef)
	requireNoError(t, err)
	assertEqual(t, "no extra hubs", len(hubs), 1)
	groups, err := m.ListConsumerGroups(ctx, hubRef)
	requireNoError(t, err)
	assertEqual(t, "no extra groups", len(groups), 2)

	roundTrip, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)
	dst, _ := newMock()
	requireNoError(t, dst.Restore(ctx, roundTrip))

	group, err = dst.GetConsumerGroup(ctx, hubRef, "MIXEDGROUP")
	requireNoError(t, err)
	assertEqual(t, "round trip group", group, updated)

	existed, err := dst.DeleteAuthorizationRule(ctx, owner, "MIXEDRULE")
	requireNoError(t, err)
	assertEqual(t, "deleted restored rule", existed, true)
}

// Earlier versions could save two resources with names differing only in case.
// Reject ambiguous legacy state instead of silently discarding a resource.
func TestRestoreRejectsCaseCollisions(t *testing.T) {
	ctx := context.Background()

	for _, children := range []string{
		`"hubs":{"Hub":{"hub":{"name":"Hub"}},"hub":{"hub":{"name":"hub"}}}`,
		`"rules":{"Rule":{"rule":{"name":"Rule"}},"rule":{"rule":{"name":"rule"}}}`,
		`"hubs":{"hub":{"hub":{"name":"hub"},"consumerGroups":{"Group":{"name":"Group"},"group":{"name":"group"}}}}`,
		`"hubs":{"hub":{"hub":{"name":"hub"},"rules":{"Rule":{"rule":{"name":"Rule"}},"rule":{"rule":{"name":"rule"}}}}}`,
	} {
		m, _ := newHub(t)

		before, err := snapshottest.Take(ctx, m, snapshot.Options{})
		requireNoError(t, err)
		err = m.Restore(ctx, snapshot.Segment{State: json.RawMessage(`{"orders-ns":{` + children + `}}`)})
		if err == nil {
			t.Errorf("restore succeeded with a case collision: %s", children)
			continue
		}

		after, err := snapshottest.Take(ctx, m, snapshot.Options{})
		requireNoError(t, err)
		assertEqual(t, "state after rejected restore", after.State, before.State)
	}
}
