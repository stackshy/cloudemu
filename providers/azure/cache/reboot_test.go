package cache

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestForceRebootCache(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	at := scope.Scope{Subscription: "sub", ResourceGroup: "rg"}

	_, err := m.CreateCache(ctx, driver.CacheConfig{Name: "c1", SKUName: "Premium", ShardCount: 2, Scope: at})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if err = m.Set(ctx, "c1", "k", []byte("v"), 0); err != nil {
		t.Fatalf("set: %v", err)
	}

	bad := 2
	if err = m.ForceRebootCache(ctx, "c1", at, "AllNodes", &bad); !errors.IsInvalidArgument(err) {
		t.Fatalf("shard out of range: got %v", err)
	}

	if err = m.ForceRebootCache(ctx, "c1", at, "Everything", nil); !errors.IsInvalidArgument(err) {
		t.Fatalf("unknown reboot type: got %v", err)
	}

	other := scope.Scope{Subscription: "sub", ResourceGroup: "other"}
	if err = m.ForceRebootCache(ctx, "c1", other, "AllNodes", nil); !errors.IsNotFound(err) {
		t.Fatalf("another resource group: got %v", err)
	}

	shard := 1
	if err = m.ForceRebootCache(ctx, "c1", at, "PrimaryNode", &shard); err != nil {
		t.Fatalf("reboot primary: %v", err)
	}

	if _, err = m.Get(ctx, "c1", "k"); err != nil {
		t.Fatalf("the replica keeps the data: %v", err)
	}

	if err = m.ForceRebootCache(ctx, "c1", at, "AllNodes", nil); err != nil {
		t.Fatalf("reboot all: %v", err)
	}

	if _, err = m.Get(ctx, "c1", "k"); !errors.IsNotFound(err) {
		t.Fatalf("a reboot of every node loses the data: got %v", err)
	}
}
