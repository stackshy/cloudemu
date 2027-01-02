package cache

import (
	"context"
	"slices"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/azureidentity"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var (
	homeGroup  = scope.Scope{Subscription: "s", ResourceGroup: "rg"}
	otherGroup = scope.Scope{Subscription: "s", ResourceGroup: "other"}
)

func TestCacheIsFoundOnlyInItsResourceGroup(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	if _, err := m.CreateCache(ctx, driver.CacheConfig{Name: "c1", Scope: homeGroup}); err != nil {
		t.Fatal(err)
	}

	if _, err := m.GetCacheInScope(ctx, "c1", homeGroup); err != nil {
		t.Fatalf("get in its group: %v", err)
	}

	const outside = "cache c1 not found in resource group other"

	calls := map[string]struct {
		call    func() error
		message string
	}{
		"get": {func() error { _, err := m.GetCacheInScope(ctx, "c1", otherGroup); return err }, outside},
		"update": {func() error {
			_, err := m.UpdateCacheInScope(ctx, driver.CacheConfig{Name: "c1", Scope: otherGroup})
			return err
		}, outside},
		"regenerate": {func() error { return m.CheckKeyRequest(ctx, "c1", otherGroup, keyPrimary) }, outside},
		"parent": {func() error { _, err := m.ParentCache(ctx, "c1", otherGroup); return err },
			"Can not perform requested operation on nested resource. Parent resource 'c1' not found."},
	}

	for name, tc := range calls {
		if err := tc.call(); !errors.IsNotFound(err) || errors.Message(err) != tc.message {
			t.Errorf("%s: err = %v, want NotFound %q", name, err, tc.message)
		}
	}
}

func TestCacheRefusals(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	mustCreate(t, m, "c1")

	const premium = "shardCount/replicasPerPrimary require a Premium SKU"

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "shards on a standard cache", Reason: "InvalidParameterValue", Message: premium, Call: func() error {
			_, err := m.CreateCache(ctx, driver.CacheConfig{Name: "c2", SKUName: "Standard", SKUCapacity: 1, ShardCount: 1})
			return err
		}},
		{Name: "replicas on an update without a sku", Reason: "InvalidParameterValue", Message: premium, Call: func() error {
			_, err := m.UpdateCacheInScope(ctx, driver.CacheConfig{Name: "c1", ReplicasPerPrimary: 1})
			return err
		}},
		{Name: "unknown key", Reason: "InvalidParameterValue", Message: "keyType must be Primary or Secondary", Call: func() error {
			return m.CheckKeyRequest(ctx, "ghost", otherGroup, "Third")
		}},
		{Name: "no patch schedule entries", Reason: reasonInvalidBody, Message: "properties.scheduleEntries is required", Call: func() error {
			_, err := m.SetPatchSchedule(ctx, "c1", nil)
			return err
		}},
		{Name: "no start hour", Reason: reasonInvalidBody, Message: "startHourUtc is required", Call: func() error {
			_, err := m.SetPatchSchedule(ctx, "c1", []driver.PatchScheduleEntry{{DayOfWeek: "Monday", StartHourUTC: driver.NoStartHour}})
			return err
		}},
	})
}

func TestCacheDefaults(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	info, err := m.CreateCache(ctx, driver.CacheConfig{Name: "c1", SKUName: "Basic", SKUCapacity: 2})
	if err != nil {
		t.Fatal(err)
	}

	if info.NodeType != "Basic_C2" || info.Location != "eastus" || info.RedisVersion != "6.0" {
		t.Errorf("cache = %s %s %s, want Basic_C2 eastus 6.0", info.NodeType, info.Location, info.RedisVersion)
	}
}

func TestRestoreFillsDefaultsOfOlderState(t *testing.T) {
	m, _ := newTestMock()

	seg := snapshot.Segment{State: []byte(`{"caches":{"c1":{"info":{"Name":"c1"}}}}`)}
	if err := m.Restore(context.Background(), seg); err != nil {
		t.Fatal(err)
	}

	info, err := m.GetCache(context.Background(), "c1")
	wantARN := "/subscriptions/123456789012/resourceGroups/default/providers/Microsoft.Cache/redis/c1"
	if err != nil || info.Location != "eastus" || info.RedisVersion != "6.0" || info.ARN != wantARN {
		t.Errorf("restored cache = %+v %v, want location, version and ARN %q filled", info, err, wantARN)
	}
}

// TestCacheReplaceResetsOmittedSettings is #2593 item AZ-289: a PUT carries the
// whole desired state, so a setting the request leaves out goes back to its
// create-time default, while a PATCH keeps merging.
func TestCacheReplaceResetsOmittedSettings(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	enabled := true

	created, err := m.CreateCache(ctx, driver.CacheConfig{
		Name:                "c1",
		Scope:               homeGroup,
		Location:            "eastus",
		SKUName:             "Standard",
		SKUFamily:           "C",
		SKUCapacity:         1,
		Tags:                map[string]string{"a": "1"},
		Zones:               []string{"1"},
		EnableNonSSLPort:    &enabled,
		MinimumTLSVersion:   "1.2",
		PublicNetworkAccess: "Disabled",
		RedisConfiguration:  map[string]string{"maxmemory-policy": "noeviction"},
	})
	if err != nil {
		t.Fatalf("CreateCache: %v", err)
	}

	// A PUT that names only the location and the SKU: everything else returns to
	// the create-time default.
	replaced, err := m.ReplaceCacheInScope(ctx, driver.CacheConfig{
		Name:        "c1",
		Scope:       homeGroup,
		Location:    "eastus",
		SKUName:     "Standard",
		SKUFamily:   "C",
		SKUCapacity: 1,
	})
	if err != nil {
		t.Fatalf("ReplaceCacheInScope: %v", err)
	}

	if len(replaced.Tags) != 0 {
		t.Errorf("tags = %v, want none after a PUT without tags", replaced.Tags)
	}

	if len(replaced.Zones) != 0 {
		t.Errorf("zones = %v, want none after a PUT without zones", replaced.Zones)
	}

	if replaced.RedisConfiguration != nil {
		t.Errorf("redisConfiguration = %v, want none after a PUT without it", replaced.RedisConfiguration)
	}

	if replaced.EnableNonSSLPort == nil || *replaced.EnableNonSSLPort {
		t.Errorf("enableNonSslPort = %v, want the default false", replaced.EnableNonSSLPort)
	}

	if replaced.MinimumTLSVersion != "" {
		t.Errorf("minimumTlsVersion = %q, want the default", replaced.MinimumTLSVersion)
	}

	if replaced.PublicNetworkAccess != "Enabled" {
		t.Errorf("publicNetworkAccess = %q, want the default Enabled", replaced.PublicNetworkAccess)
	}

	// What only a create sets survives the PUT.
	if replaced.Endpoint != created.Endpoint {
		t.Errorf("endpoint = %q, want the create-time %q", replaced.Endpoint, created.Endpoint)
	}

	if replaced.PrimaryKey != created.PrimaryKey || replaced.SecondaryKey != created.SecondaryKey {
		t.Error("access keys changed on a PUT, want the create-time keys")
	}

	if replaced.CreatedAt != created.CreatedAt {
		t.Errorf("createdAt = %q, want the create-time %q", replaced.CreatedAt, created.CreatedAt)
	}

	if replaced.Location != "eastus" {
		t.Errorf("location = %q, want eastus", replaced.Location)
	}

	// A PATCH keeps merging: the fields it supplies change, and a setting it
	// leaves out keeps the value the cache already had.
	if _, err := m.ReplaceCacheInScope(ctx, driver.CacheConfig{
		Name:                "c1",
		Scope:               homeGroup,
		PublicNetworkAccess: "Disabled",
		MinimumTLSVersion:   "1.2",
	}); err != nil {
		t.Fatalf("ReplaceCacheInScope with settings: %v", err)
	}

	patched, err := m.UpdateCacheInScope(ctx, driver.CacheConfig{
		Name:  "c1",
		Scope: homeGroup,
		Tags:  map[string]string{"b": "2"},
		Zones: []string{"2"},
	})
	if err != nil {
		t.Fatalf("UpdateCacheInScope: %v", err)
	}

	if patched.Tags["b"] != "2" {
		t.Errorf("tags = %v, want b=2 applied by the PATCH", patched.Tags)
	}

	if len(patched.Zones) != 1 || patched.Zones[0] != "2" {
		t.Errorf("zones = %v, want [2] applied by the PATCH", patched.Zones)
	}

	if patched.PublicNetworkAccess != "Disabled" || patched.MinimumTLSVersion != "1.2" {
		t.Errorf("publicNetworkAccess = %q, minimumTlsVersion = %q, want the values the PATCH left alone",
			patched.PublicNetworkAccess, patched.MinimumTLSVersion)
	}
}

// TestCacheReplaceRefusesLocationChange is the second half of #2593 AZ-289: a
// cache's location is set at create, so a PUT naming another one is refused.
func TestCacheReplaceRefusesLocationChange(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	mustCreate(t, m, "c1")

	_, err := m.ReplaceCacheInScope(ctx, driver.CacheConfig{Name: "c1", Scope: homeGroup, Location: "westus"})
	if !errors.IsInvalidArgument(err) || errors.ReasonOf(err) != "InvalidParameterValue" ||
		errors.Message(err) != "location can only be set at create" {
		t.Fatalf("err = %v, want InvalidParameterValue %q", err, "location can only be set at create")
	}

	// The same region in another spelling is the same region, not a change.
	if _, err := m.ReplaceCacheInScope(ctx, driver.CacheConfig{Name: "c1", Scope: homeGroup, Location: "East US"}); err != nil {
		t.Fatalf("a PUT naming East US for a cache in eastus: %v", err)
	}

	// The stored location is unchanged.
	info, err := m.GetCacheInScope(ctx, "c1", homeGroup)
	if err != nil {
		t.Fatal(err)
	}

	if info.Location != "eastus" {
		t.Errorf("location = %q, want eastus", info.Location)
	}
}

// TestCacheReplaceIsScoped: a replace of a cache in another resource group is
// NotFound, like every other scoped call.
func TestCacheReplaceIsScoped(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	if _, err := m.CreateCache(ctx, driver.CacheConfig{Name: "c1", Scope: homeGroup}); err != nil {
		t.Fatal(err)
	}

	_, err := m.ReplaceCacheInScope(ctx, driver.CacheConfig{Name: "c1", Scope: otherGroup})
	if !errors.IsNotFound(err) || errors.Message(err) != "cache c1 not found in resource group other" {
		t.Fatalf("err = %v, want NotFound in the other group", err)
	}
}

// TestCacheNameIgnoresCase checks that a cache is found in any letter case and
// keeps the name it was created with, and that no second cache can take it.
func TestCacheNameIgnoresCase(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	if _, err := m.CreateCache(ctx, driver.CacheConfig{Name: "red1", Scope: homeGroup}); err != nil {
		t.Fatal(err)
	}

	if _, err := m.CreateCache(ctx, driver.CacheConfig{Name: "RED1", Scope: otherGroup}); !errors.IsAlreadyExists(err) {
		t.Errorf("create RED1 = %v, want AlreadyExists", err)
	}

	calls := map[string]func() (*driver.CacheInfo, error){
		"get": func() (*driver.CacheInfo, error) { return m.GetCacheInScope(ctx, "RED1", homeGroup) },
		"replace": func() (*driver.CacheInfo, error) {
			return m.ReplaceCacheInScope(ctx, driver.CacheConfig{Name: "RED1", Scope: homeGroup})
		},
		"update": func() (*driver.CacheInfo, error) {
			return m.UpdateCacheInScope(ctx, driver.CacheConfig{Name: "RED1", Scope: homeGroup})
		},
	}

	for name, call := range calls {
		if info, err := call(); err != nil || info.Name != "red1" {
			t.Errorf("%s RED1 = %+v %v, want red1", name, info, err)
		}
	}

	if _, err := m.PutFirewallRule(ctx, "RED1", driver.FirewallRule{Name: "r1", StartIP: "10.0.0.1", EndIP: "10.0.0.2"}); err != nil {
		t.Errorf("put a rule of RED1: %v", err)
	}

	if rules, err := m.ListFirewallRules(ctx, "red1"); err != nil || len(rules) != 1 {
		t.Errorf("rules of red1 = %v %v, want the one put under RED1", rules, err)
	}

	if err := m.DeleteCache(ctx, "RED1"); err != nil {
		t.Errorf("delete RED1: %v", err)
	}

	if _, err := m.GetCache(ctx, "red1"); !errors.IsNotFound(err) {
		t.Errorf("get after the delete = %v, want NotFound", err)
	}
}

// recordingMonitoring keeps the cacheName of each metric.
type recordingMonitoring struct {
	mondriver.Monitoring
	names []string
}

func (r *recordingMonitoring) PutMetricData(_ context.Context, data []mondriver.MetricDatum) error {
	for _, d := range data {
		r.names = append(r.names, d.Dimensions["cacheName"])
	}

	return nil
}

// TestMetricsUseTheStoredName checks that a command sent in another letter case
// counts for the cache as it was created.
func TestMetricsUseTheStoredName(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	mon := &recordingMonitoring{}
	m.SetMonitoring(mon)
	mustCreate(t, m, "red1")

	if err := m.Set(ctx, "RED1", "n", []byte("1"), 0); err != nil {
		t.Fatal(err)
	}

	if _, err := m.Get(ctx, "RED1", "n"); err != nil {
		t.Fatal(err)
	}

	if _, err := m.Incr(ctx, "RED1", "n"); err != nil {
		t.Fatal(err)
	}

	if err := m.Delete(ctx, "RED1", "n"); err != nil {
		t.Fatal(err)
	}

	if got := slices.Compact(mon.names); !slices.Equal(got, []string{"red1"}) {
		t.Errorf("cacheName = %v, want only red1", got)
	}
}

// TestRestoreOlderKeys loads a state saved when the keys kept the case of the
// name.
func TestRestoreOlderKeys(t *testing.T) {
	m, _ := newTestMock()

	seg := snapshot.Segment{State: []byte(`{"caches":{"Red1":{"info":{"Name":"Red1"}}}}`)}
	if err := m.Restore(context.Background(), seg); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"Red1", "red1"} {
		if info, err := m.GetCache(context.Background(), name); err != nil || info.Name != "Red1" {
			t.Errorf("get %s = %+v %v, want Red1", name, info, err)
		}
	}
}

// TestCacheReplaceResultIsACopy: the value a replace hands back does not alias
// stored state, so a caller editing it cannot change the cache.
func TestCacheReplaceResultIsACopy(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	enabled := true

	if _, err := m.CreateCache(ctx, driver.CacheConfig{Name: "c1", Scope: homeGroup}); err != nil {
		t.Fatal(err)
	}

	result, err := m.ReplaceCacheInScope(ctx, driver.CacheConfig{
		Name:               "c1",
		Scope:              homeGroup,
		Tags:               map[string]string{"a": "1"},
		Zones:              []string{"1"},
		RedisConfiguration: map[string]string{"maxmemory-policy": "noeviction"},
		EnableNonSSLPort:   &enabled,
	})
	if err != nil {
		t.Fatalf("ReplaceCacheInScope: %v", err)
	}

	result.Tags["edited"] = "yes"
	result.Zones[0] = "9"
	result.RedisConfiguration["maxmemory-policy"] = "allkeys-lru"
	*result.EnableNonSSLPort = false

	info, err := m.GetCacheInScope(ctx, "c1", homeGroup)
	if err != nil {
		t.Fatal(err)
	}

	if _, ok := info.Tags["edited"]; ok {
		t.Error("editing the returned tags changed the stored cache")
	}

	if len(info.Zones) != 1 || info.Zones[0] != "1" {
		t.Errorf("stored zones = %v, want [1]", info.Zones)
	}

	if info.RedisConfiguration["maxmemory-policy"] != "noeviction" {
		t.Errorf("stored redisConfiguration = %v, want maxmemory-policy=noeviction", info.RedisConfiguration)
	}

	if info.EnableNonSSLPort == nil || !*info.EnableNonSSLPort {
		t.Errorf("stored enableNonSslPort = %v, want true", info.EnableNonSSLPort)
	}
}

// TestRestoredIdentityKeepsPrincipal checks that sending the same system-assigned
// identity again does not change the principal of an older saved cache.
func TestRestoredIdentityKeepsPrincipal(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	seg := snapshot.Segment{State: []byte(
		`{"caches":{"c1":{"info":{"Name":"c1","Identity":{"Type":"SystemAssigned","PrincipalID":"old","TenantID":"t"}}}}}`)}
	if err := m.Restore(ctx, seg); err != nil {
		t.Fatal(err)
	}

	cfg := driver.CacheConfig{Name: "c1", Identity: &azureidentity.Identity{Type: "SystemAssigned"}}

	patched, err := m.UpdateCache(ctx, cfg)
	if err != nil || patched.Identity.PrincipalID != "old" || patched.Identity.TenantID != "t" {
		t.Fatalf("PATCH identity = %+v %v, want principal %q", patched.Identity, err, "old")
	}

	replaced, err := m.ReplaceCacheInScope(ctx, cfg)
	if err != nil || replaced.Identity.PrincipalID != "old" || replaced.Identity.TenantID != "t" {
		t.Fatalf("PUT identity = %+v %v, want principal %q", replaced.Identity, err, "old")
	}
}
