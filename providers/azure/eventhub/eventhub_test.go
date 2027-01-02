package eventhub

import (
	"context"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/eventhub/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var (
	start = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	nsRef = driver.NamespaceRef{Subscription: "sub", ResourceGroup: "rg", Name: "orders-ns"}
	hub   = driver.HubRef{Namespace: nsRef, Name: "orders"}
)

func newMock() (*Mock, *config.FakeClock) {
	clk := config.NewFakeClock(start)

	return New(config.NewOptions(config.WithClock(clk))), clk
}

func ptr[T any](v T) *T { return &v }

func requireNoError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertEqual(t *testing.T, what string, got, want any) {
	t.Helper()

	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %+v, want %+v", what, got, want)
	}
}

func assertCode(t *testing.T, what string, err error, want cerrors.Code) {
	t.Helper()

	if err == nil || cerrors.GetCode(err) != want {
		t.Errorf("%s: error %v, want code %s", what, err, want)
	}
}

// newHub returns a mock with the namespace nsRef and the event hub hub.
func newHub(t *testing.T) (*Mock, *config.FakeClock) {
	t.Helper()

	m, clk := newMock()

	_, created, err := m.CreateOrUpdateNamespace(context.Background(), nsRef, driver.NamespaceInput{})
	requireNoError(t, err)
	assertEqual(t, "created", created, true)

	_, err = m.CreateOrUpdateEventHub(context.Background(), nsRef, hub.Name, driver.HubInput{})
	requireNoError(t, err)

	return m, clk
}

func TestNamespaceLifecycle(t *testing.T) {
	ctx := context.Background()
	m, clk := newMock()

	tags := map[string]string{"env": "prod"}

	ns, created, err := m.CreateOrUpdateNamespace(ctx, nsRef, driver.NamespaceInput{Tags: tags})
	requireNoError(t, err)

	want := &driver.Namespace{
		Subscription: "sub", ResourceGroup: "rg", Name: "orders-ns", Location: "eastus",
		Tags: map[string]string{"env": "prod"}, SKU: driver.SKU{Name: "Standard", Tier: "Standard", Capacity: ptr[int32](1)},
		Settings:          driver.NamespaceSettings{MaximumThroughputUnits: ptr[int32](0)},
		ProvisioningState: "Succeeded", Status: "Active", MetricID: "sub:orders-ns",
		ServiceBusEndpoint: "https://orders-ns.servicebus.windows.net:443/", CreatedAt: start, UpdatedAt: start,
	}
	assertEqual(t, "created", created, true)
	assertEqual(t, "namespace", ns, want)

	// Neither the request nor a reply shares memory with the store.
	tags["env"], ns.Tags["env"], *ns.SKU.Capacity = "x", "y", 9
	ns, err = m.GetNamespace(ctx, nsRef)
	requireNoError(t, err)
	assertEqual(t, "namespace read back", ns, want)

	clk.Advance(time.Minute)

	ns, err = m.UpdateNamespace(ctx, nsRef, driver.NamespaceInput{Settings: driver.NamespaceSettings{KafkaEnabled: ptr(false)}})
	requireNoError(t, err)

	want.Settings.KafkaEnabled = ptr(false)
	want.UpdatedAt = start.Add(time.Minute)
	assertEqual(t, "namespace after a one-field update", ns, want)

	ns, err = m.UpdateNamespace(ctx, nsRef, driver.NamespaceInput{
		Location: "westus", Tags: map[string]string{"a": "b"}, SKU: &driver.SKU{Name: "Premium"},
		Settings: driver.NamespaceSettings{
			IsAutoInflateEnabled: ptr(true), MaximumThroughputUnits: ptr[int32](8), ZoneRedundant: ptr(true), DisableLocalAuth: ptr(true),
		},
	})
	requireNoError(t, err)

	want.Location, want.Tags = "westus", map[string]string{"a": "b"}
	want.SKU = driver.SKU{Name: "Premium", Tier: "Premium", Capacity: ptr[int32](1)}
	want.Settings = driver.NamespaceSettings{
		IsAutoInflateEnabled: ptr(true), MaximumThroughputUnits: ptr[int32](8), KafkaEnabled: ptr(false),
		ZoneRedundant: ptr(true), DisableLocalAuth: ptr(true),
	}
	assertEqual(t, "namespace after a full update", ns, want)

	ns, created, err = m.CreateOrUpdateNamespace(ctx, nsRef, driver.NamespaceInput{Location: "westus"})
	requireNoError(t, err)
	assertEqual(t, "created on a replace", created, false)
	assertEqual(t, "tags after a replace", len(ns.Tags), 0)
	assertEqual(t, "createdAt after a replace", ns.CreatedAt, start)

	existed, err := m.DeleteNamespace(ctx, nsRef)
	requireNoError(t, err)
	assertEqual(t, "existed", existed, true)

	existed, err = m.DeleteNamespace(ctx, nsRef)
	requireNoError(t, err)
	assertEqual(t, "existed on a second delete", existed, false)
}

func TestNamespaceNamesAreGlobal(t *testing.T) {
	ctx := context.Background()
	m, _ := newHub(t)

	other := driver.NamespaceRef{Subscription: "sub", ResourceGroup: "other", Name: "ORDERS-NS"}

	_, _, err := m.CreateOrUpdateNamespace(ctx, other, driver.NamespaceInput{})
	assertCode(t, "create a taken name", err, cerrors.AlreadyExists)

	_, err = m.UpdateNamespace(ctx, other, driver.NamespaceInput{})
	assertCode(t, "update through another group", err, cerrors.NotFound)

	existed, err := m.DeleteNamespace(ctx, other)
	requireNoError(t, err)
	assertEqual(t, "deleted through another group", existed, false)

	for name, want := range map[string]bool{"Orders-NS": false, "free": true} {
		available, err := m.CheckNamespaceName(ctx, name)
		requireNoError(t, err)
		assertEqual(t, "available "+name, available, want)
	}
}

func TestListAndPurgeByResourceGroup(t *testing.T) {
	ctx := context.Background()
	m, _ := newMock()

	for _, ref := range []driver.NamespaceRef{
		{Subscription: "sub", ResourceGroup: "rg1", Name: "b"},
		{Subscription: "sub", ResourceGroup: "rg1", Name: "a"},
		{Subscription: "sub", ResourceGroup: "rg2", Name: "c"},
		{Subscription: "sub2", ResourceGroup: "rg1", Name: "d"},
	} {
		_, _, err := m.CreateOrUpdateNamespace(ctx, ref, driver.NamespaceInput{})
		requireNoError(t, err)
	}

	names := func(sub, rg string) string {
		list, err := m.ListNamespaces(ctx, sub, rg)
		requireNoError(t, err)

		out := make([]string, 0, len(list))
		for i := range list {
			out = append(out, list[i].Name)
		}

		return strings.Join(out, ",")
	}

	assertEqual(t, "subscription list", names("SUB", ""), "a,b,c")
	assertEqual(t, "group list", names("sub", "RG1"), "a,b")

	requireNoError(t, m.Purge(ctx, scope.Scope{Subscription: "sub", ResourceGroup: "RG1"}))
	assertEqual(t, "after the purge", names("sub", ""), "c")
	assertEqual(t, "other subscription after the purge", names("sub2", ""), "d")
}

func TestEventHubLifecycle(t *testing.T) {
	ctx := context.Background()
	m, clk := newHub(t)

	want := &driver.Hub{
		Name: "orders", PartitionCount: 4, MessageRetentionInDays: 7, Status: "Active",
		PartitionIDs: []string{"0", "1", "2", "3"}, CreatedAt: start, UpdatedAt: start,
	}

	got, err := m.GetEventHub(ctx, nsRef, "orders")
	requireNoError(t, err)
	assertEqual(t, "event hub", got, want)

	clk.Advance(time.Hour)

	got, err = m.CreateOrUpdateEventHub(ctx, nsRef, "orders", driver.HubInput{
		PartitionCount: ptr[int64](2), MessageRetentionInDays: ptr[int64](1),
	})
	requireNoError(t, err)

	want.PartitionCount, want.MessageRetentionInDays, want.PartitionIDs = 2, 1, []string{"0", "1"}
	want.UpdatedAt = start.Add(time.Hour)
	assertEqual(t, "updated event hub", got, want)

	_, err = m.CreateOrUpdateEventHub(ctx, nsRef, "audit", driver.HubInput{})
	requireNoError(t, err)

	list, err := m.ListEventHubs(ctx, nsRef)
	requireNoError(t, err)

	if len(list) != 2 || list[0].Name != "audit" || list[1].Name != "orders" {
		t.Errorf("event hubs = %+v, want audit, orders", list)
	}

	for _, want := range []bool{true, false} {
		existed, err := m.DeleteEventHub(ctx, nsRef, "orders")
		requireNoError(t, err)
		assertEqual(t, "existed", existed, want)
	}

	_, err = m.GetEventHub(ctx, nsRef, "orders")
	assertCode(t, "get a deleted event hub", err, cerrors.NotFound)
}

func TestEventHubLimits(t *testing.T) {
	ctx := context.Background()

	for _, tc := range []struct {
		name, tier string
		in         driver.HubInput
		wantErr    string
	}{
		{"zero partitions", "Premium", driver.HubInput{PartitionCount: ptr[int64](0)}, "partitionCount must be at least 1"},
		{"standard partitions", "Standard", driver.HubInput{PartitionCount: ptr[int64](33)},
			"partitionCount 33 exceeds the maximum of 32 for the Standard tier"},
		{"premium partitions", "Premium", driver.HubInput{PartitionCount: ptr[int64](100)}, ""},
		{"dedicated partitions", "Premium", driver.HubInput{PartitionCount: ptr[int64](1024)}, ""},
		{"endless partitions", "Premium", driver.HubInput{PartitionCount: ptr[int64](1 << 40)},
			"partitionCount 1099511627776 exceeds the maximum of 1024 for the Premium tier"},
		{"zero retention", "Premium", driver.HubInput{MessageRetentionInDays: ptr[int64](0)}, "messageRetentionInDays must be at least 1"},
		{"basic retention", "Basic", driver.HubInput{MessageRetentionInDays: ptr[int64](2)},
			"messageRetentionInDays 2 exceeds the maximum of 1 for the Basic tier"},
		{"premium retention", "Premium", driver.HubInput{MessageRetentionInDays: ptr[int64](90)}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := newMock()

			_, _, err := m.CreateOrUpdateNamespace(ctx, nsRef, driver.NamespaceInput{SKU: &driver.SKU{Name: tc.tier}})
			requireNoError(t, err)

			_, err = m.CreateOrUpdateEventHub(ctx, nsRef, "h", tc.in)
			if tc.wantErr == "" {
				requireNoError(t, err)
				return
			}

			assertCode(t, "create", err, cerrors.InvalidArgument)
			assertEqual(t, "message", cerrors.Message(err), tc.wantErr)

			_, err = m.GetEventHub(ctx, nsRef, "h")
			assertCode(t, "get a rejected event hub", err, cerrors.NotFound)
		})
	}
}

func TestConsumerGroupLifecycle(t *testing.T) {
	ctx := context.Background()
	m, clk := newHub(t)

	_, err := m.CreateOrUpdateConsumerGroup(ctx, hub, "workers", "a")
	requireNoError(t, err)
	clk.Advance(time.Second)

	got, err := m.CreateOrUpdateConsumerGroup(ctx, hub, "workers", "b")
	requireNoError(t, err)

	want := &driver.ConsumerGroup{Name: "workers", UserMetadata: "b", CreatedAt: start, UpdatedAt: start.Add(time.Second)}
	assertEqual(t, "consumer group", got, want)

	got, err = m.GetConsumerGroup(ctx, hub, "workers")
	requireNoError(t, err)
	assertEqual(t, "consumer group read back", got, want)

	list, err := m.ListConsumerGroups(ctx, hub)
	requireNoError(t, err)

	if len(list) != 2 || list[0].Name != "$Default" || list[1].Name != "workers" {
		t.Errorf("consumer groups = %+v, want $Default, workers", list)
	}

	_, err = m.DeleteConsumerGroup(ctx, hub, "$default")
	assertCode(t, "delete $Default", err, cerrors.InvalidArgument)

	for _, want := range []bool{true, false} {
		existed, err := m.DeleteConsumerGroup(ctx, hub, "workers")
		requireNoError(t, err)
		assertEqual(t, "existed", existed, want)
	}

	_, err = m.GetConsumerGroup(ctx, hub, "workers")
	assertCode(t, "get a deleted consumer group", err, cerrors.NotFound)
}

func TestAuthorizationRuleLifecycle(t *testing.T) {
	ctx := context.Background()
	m, _ := newHub(t)

	for _, tc := range []struct {
		name, suffix string
		owner        driver.RuleOwner
	}{
		{"namespace", "", driver.RuleOwner{Namespace: nsRef}},
		{"event hub", ";EntityPath=orders", driver.RuleOwner{Namespace: nsRef, Hub: "orders"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, err := m.ListAuthorizationRules(ctx, tc.owner)
			requireNoError(t, err)

			_, err = m.CreateOrUpdateAuthorizationRule(ctx, tc.owner, "send", []string{"Listen"})
			requireNoError(t, err)

			keys, err := m.ListKeys(ctx, tc.owner, "send")
			requireNoError(t, err)
			assertEqual(t, "primary connection string", keys.PrimaryConnectionString,
				"Endpoint=sb://orders-ns.servicebus.windows.net/;SharedAccessKeyName=send;SharedAccessKey="+keys.PrimaryKey+tc.suffix)

			rule, err := m.CreateOrUpdateAuthorizationRule(ctx, tc.owner, "send", []string{"Send"})
			requireNoError(t, err)
			assertEqual(t, "rights", rule.Rights, []string{"Send"})

			got, err := m.ListKeys(ctx, tc.owner, "send")
			requireNoError(t, err)
			assertEqual(t, "keys after a new PUT", got, keys)

			primary, err := m.RegenerateKeys(ctx, tc.owner, "send", "PrimaryKey", "")
			requireNoError(t, err)

			if primary.PrimaryKey == keys.PrimaryKey || primary.SecondaryKey != keys.SecondaryKey {
				t.Errorf("RegenerateKeys(PrimaryKey) = %+v, before %+v", primary, keys)
			}

			secondary, err := m.RegenerateKeys(ctx, tc.owner, "send", "secondaryKey", "mine")
			requireNoError(t, err)

			if secondary.PrimaryKey != primary.PrimaryKey || secondary.SecondaryKey != "mine" {
				t.Errorf("RegenerateKeys(SecondaryKey) = %+v, before %+v", secondary, primary)
			}

			after, err := m.ListAuthorizationRules(ctx, tc.owner)
			requireNoError(t, err)
			assertEqual(t, "rules added", len(after)-len(before), 1)

			for _, want := range []bool{true, false} {
				existed, err := m.DeleteAuthorizationRule(ctx, tc.owner, "send")
				requireNoError(t, err)
				assertEqual(t, "existed", existed, want)
			}

			_, err = m.GetAuthorizationRule(ctx, tc.owner, "send")
			assertCode(t, "get a deleted rule", err, cerrors.NotFound)

			_, err = m.RegenerateKeys(ctx, tc.owner, "send", "PrimaryKey", "")
			assertCode(t, "regenerate a deleted rule", err, cerrors.NotFound)
		})
	}
}

func TestNetworkRuleSet(t *testing.T) {
	ctx := context.Background()
	m, _ := newHub(t)

	got, err := m.GetNetworkRuleSet(ctx, nsRef)
	requireNoError(t, err)
	assertEqual(t, "default rule set", got, &driver.NetworkRuleSet{
		Location: "eastus", DefaultAction: "Allow", PublicNetworkAccess: "Enabled",
		VirtualNetworkRules: []json.RawMessage{}, IPRules: []driver.IPRule{},
	})

	in := &driver.NetworkRuleSet{
		DefaultAction: "Deny", PublicNetworkAccess: "Disabled", TrustedServiceAccessEnabled: true,
		VirtualNetworkRules: []json.RawMessage{json.RawMessage(`{"subnet":{"id":"s"}}`)},
		IPRules:             []driver.IPRule{{IPMask: "10.0.0.0/8", Action: "Allow"}},
	}

	put, err := m.PutNetworkRuleSet(ctx, nsRef, in)
	requireNoError(t, err)

	want := in.Clone()
	want.Location = "eastus"
	assertEqual(t, "stored rule set", put, &want)

	in.IPRules[0].IPMask, put.VirtualNetworkRules[0][0] = "x", 'x'
	got, err = m.GetNetworkRuleSet(ctx, nsRef)
	requireNoError(t, err)
	assertEqual(t, "rule set read back", got, &want)
}

// TestMissingParent checks every call under a missing namespace or event hub
// returns NotFound and names what is missing.
func TestMissingParent(t *testing.T) {
	ctx := context.Background()
	m, _ := newHub(t)

	noNS := nsRef
	noNS.ResourceGroup = "other"

	noHub := driver.HubRef{Namespace: nsRef, Name: "gone"}
	hubInNoNS := driver.HubRef{Namespace: noNS, Name: "orders"}
	ruleNoNS := driver.RuleOwner{Namespace: noNS}
	ruleNoHub := driver.RuleOwner{Namespace: nsRef, Hub: "gone"}

	const (
		nsMsg   = "namespace not found: orders-ns"
		ruleMsg = "authorization rule scope not found"
	)

	for _, tc := range []struct {
		name, want string
		call       func() error
	}{
		{"GetNamespace", nsMsg, func() error { _, err := m.GetNamespace(ctx, noNS); return err }},
		{"CreateOrUpdateEventHub", nsMsg, func() error {
			_, err := m.CreateOrUpdateEventHub(ctx, noNS, "h", driver.HubInput{PartitionCount: ptr[int64](0)})
			return err
		}},
		{"GetEventHub", nsMsg, func() error { _, err := m.GetEventHub(ctx, noNS, "orders"); return err }},
		{"DeleteEventHub", nsMsg, func() error { _, err := m.DeleteEventHub(ctx, noNS, "orders"); return err }},
		{"ListEventHubs", nsMsg, func() error { _, err := m.ListEventHubs(ctx, noNS); return err }},
		{"GetNetworkRuleSet", nsMsg, func() error { _, err := m.GetNetworkRuleSet(ctx, noNS); return err }},
		{"PutNetworkRuleSet", nsMsg, func() error { _, err := m.PutNetworkRuleSet(ctx, noNS, &driver.NetworkRuleSet{}); return err }},
		{"CreateOrUpdateConsumerGroup", "event hub not found: gone", func() error {
			_, err := m.CreateOrUpdateConsumerGroup(ctx, noHub, "g", "")
			return err
		}},
		{"GetConsumerGroup", "event hub not found: orders", func() error {
			_, err := m.GetConsumerGroup(ctx, hubInNoNS, "$Default")
			return err
		}},
		{"DeleteConsumerGroup", "event hub not found: gone", func() error {
			_, err := m.DeleteConsumerGroup(ctx, noHub, "$Default")
			return err
		}},
		{"ListConsumerGroups", "event hub not found: gone", func() error { _, err := m.ListConsumerGroups(ctx, noHub); return err }},
		{"CreateOrUpdateAuthorizationRule namespace", ruleMsg, func() error {
			_, err := m.CreateOrUpdateAuthorizationRule(ctx, ruleNoNS, "r", nil)
			return err
		}},
		{"CreateOrUpdateAuthorizationRule hub", ruleMsg, func() error {
			_, err := m.CreateOrUpdateAuthorizationRule(ctx, ruleNoHub, "r", nil)
			return err
		}},
		{"ListAuthorizationRules", ruleMsg, func() error { _, err := m.ListAuthorizationRules(ctx, ruleNoHub); return err }},
		{"ListKeys", ruleMsg, func() error { _, err := m.ListKeys(ctx, ruleNoNS, rootRuleName); return err }},
	} {
		err := tc.call()
		assertCode(t, tc.name, err, cerrors.NotFound)
		assertEqual(t, tc.name+" message", cerrors.Message(err), tc.want)
	}
}

// TestConcurrentCreates checks creates of one name and of many children lose
// no write; run with -race.
func TestConcurrentCreates(t *testing.T) {
	const n = 16

	ctx := context.Background()
	m, _ := newMock()

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		created int
	)

	for i := range n {
		wg.Go(func() {
			_, isNew, err := m.CreateOrUpdateNamespace(ctx, nsRef, driver.NamespaceInput{})
			if err == nil {
				_, err = m.CreateOrUpdateEventHub(ctx, nsRef, "h"+strconv.Itoa(i), driver.HubInput{})
			}

			if err != nil {
				t.Error(err)
			}

			if isNew {
				mu.Lock()
				created++
				mu.Unlock()
			}
		})

		wg.Go(func() {
			if _, err := snapshottest.Take(ctx, m, snapshot.Options{}); err != nil {
				t.Error(err)
			}
		})
	}

	wg.Wait()

	hubs, err := m.ListEventHubs(ctx, nsRef)
	requireNoError(t, err)
	assertEqual(t, "creates that report a new namespace", created, 1)
	assertEqual(t, "event hubs", len(hubs), n)
}

// Event Hub ARM names compare without case, but their original spelling is
// kept in the stored resources, including when a PUT updates an existing one.
func TestEventHubNameCasing(t *testing.T) {
	ctx := context.Background()
	m, clk := newHub(t)

	created, err := m.CreateOrUpdateEventHub(ctx, nsRef, "MixedHub", driver.HubInput{})
	requireNoError(t, err)
	clk.Advance(time.Second)

	got, err := m.GetEventHub(ctx, nsRef, "MIXEDHUB")
	requireNoError(t, err)
	assertEqual(t, "alternate-case GET", got, created)

	updated, err := m.CreateOrUpdateEventHub(ctx, nsRef, "mixedhub", driver.HubInput{PartitionCount: ptr[int64](2)})
	requireNoError(t, err)
	assertEqual(t, "original spelling", updated.Name, "MixedHub")
	assertEqual(t, "created time", updated.CreatedAt, created.CreatedAt)
	assertEqual(t, "updated partitions", updated.PartitionCount, int64(2))

	list, err := m.ListEventHubs(ctx, nsRef)
	requireNoError(t, err)
	assertEqual(t, "number of hubs", len(list), 2)

	existed, err := m.DeleteEventHub(ctx, nsRef, "mIxEdHuB")
	requireNoError(t, err)
	assertEqual(t, "deleted", existed, true)

	_, err = m.GetEventHub(ctx, nsRef, "MixedHub")
	assertCode(t, "deleted original", err, cerrors.NotFound)
}

func TestConsumerGroupNameCasing(t *testing.T) {
	ctx := context.Background()
	m, clk := newHub(t)
	alias := driver.HubRef{Namespace: nsRef, Name: "ORDERS"}

	created, err := m.CreateOrUpdateConsumerGroup(ctx, alias, "MixedGroup", "first")
	requireNoError(t, err)
	clk.Advance(time.Second)

	got, err := m.GetConsumerGroup(ctx, hub, "MIXEDGROUP")
	requireNoError(t, err)
	assertEqual(t, "alternate-case GET", got, created)

	updated, err := m.CreateOrUpdateConsumerGroup(ctx, alias, "mixedgroup", "second")
	requireNoError(t, err)
	assertEqual(t, "original spelling", updated.Name, "MixedGroup")
	assertEqual(t, "created time", updated.CreatedAt, created.CreatedAt)
	assertEqual(t, "updated metadata", updated.UserMetadata, "second")

	builtin, err := m.GetConsumerGroup(ctx, alias, "$default")
	requireNoError(t, err)
	assertEqual(t, "default group spelling", builtin.Name, "$Default")

	_, err = m.CreateOrUpdateConsumerGroup(ctx, alias, "$DEFAULT", "metadata")
	requireNoError(t, err)

	groups, err := m.ListConsumerGroups(ctx, alias)
	requireNoError(t, err)
	assertEqual(t, "no duplicate groups", len(groups), 2)

	_, err = m.DeleteConsumerGroup(ctx, alias, "$DEFAULT")
	assertCode(t, "delete default with different case", err, cerrors.InvalidArgument)

	existed, err := m.DeleteConsumerGroup(ctx, alias, "mIxEdGrOuP")
	requireNoError(t, err)
	assertEqual(t, "deleted", existed, true)

	_, err = m.GetConsumerGroup(ctx, hub, "MixedGroup")
	assertCode(t, "deleted original", err, cerrors.NotFound)
}

func TestAuthorizationRuleNameCasing(t *testing.T) {
	ctx := context.Background()
	m, _ := newHub(t)
	nsOwner := driver.RuleOwner{Namespace: nsRef}

	root, err := m.GetAuthorizationRule(ctx, nsOwner, "rootmanagesharedaccesskey")
	requireNoError(t, err)
	assertEqual(t, "root rule spelling", root.Name, rootRuleName)

	for _, tc := range []struct {
		name, alternateHub, canonicalHub string
	}{
		{"namespace", "", ""},
		{"hub", "ORDERS", "orders"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			owner := driver.RuleOwner{Namespace: nsRef, Hub: tc.canonicalHub}
			alias := driver.RuleOwner{Namespace: nsRef, Hub: tc.alternateHub}

			created, err := m.CreateOrUpdateAuthorizationRule(ctx, owner, "MixedRule", []string{"Listen"})
			requireNoError(t, err)
			keys, err := m.ListKeys(ctx, owner, "MixedRule")
			requireNoError(t, err)

			got, err := m.GetAuthorizationRule(ctx, alias, "MIXEDRULE")
			requireNoError(t, err)
			assertEqual(t, "alternate-case GET", got, created)

			updated, err := m.CreateOrUpdateAuthorizationRule(ctx, alias, "mixedrule", []string{"Send"})
			requireNoError(t, err)
			assertEqual(t, "original spelling", updated.Name, "MixedRule")
			assertEqual(t, "updated rights", updated.Rights, []string{"Send"})

			aliasKeys, err := m.ListKeys(ctx, alias, "MIXEDRULE")
			requireNoError(t, err)
			if !reflect.DeepEqual(aliasKeys, keys) {
				t.Fatal("keys or connection strings changed after an alternate-case PUT")
			}

			regen, err := m.RegenerateKeys(ctx, alias, "mixedrule", "SecondaryKey", "")
			requireNoError(t, err)
			if regen.PrimaryKey != keys.PrimaryKey || regen.SecondaryKey == keys.SecondaryKey {
				t.Fatal("regeneration did not update only the requested key")
			}
			assertEqual(t, "canonical key name", regen.KeyName, "MixedRule")

			list, err := m.ListAuthorizationRules(ctx, alias)
			requireNoError(t, err)
			want := 1
			if tc.canonicalHub == "" {
				want++
			}
			assertEqual(t, "no duplicate rules", len(list), want)

			existed, err := m.DeleteAuthorizationRule(ctx, alias, "mIxEdRuLe")
			requireNoError(t, err)
			assertEqual(t, "deleted", existed, true)

			_, err = m.GetAuthorizationRule(ctx, owner, "MixedRule")
			assertCode(t, "deleted original", err, cerrors.NotFound)
		})
	}
}
