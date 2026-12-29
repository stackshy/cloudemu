package cache

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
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
	if err != nil || info.Location != "eastus" || info.RedisVersion != "6.0" {
		t.Errorf("restored cache = %+v %v, want location and version filled", info, err)
	}
}
