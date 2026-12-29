package redis_test

import (
	"context"
	"fmt"
	"net"
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/stackshy/cloudemu/v2/config"
	redisengine "github.com/stackshy/cloudemu/v2/contrib/realengine/redis"
)

// TestRedisProvisionRoundTrip provisions a cache through the engine, connects to
// it with a real Redis client, runs real commands, then deprovisions and
// confirms the server is gone.
func TestRedisProvisionRoundTrip(t *testing.T) {
	eng := redisengine.New()
	t.Cleanup(func() { _ = eng.Close() })

	ctx := context.Background()

	res, err := eng.Provision(ctx, config.CacheProvisionRequest{CacheID: "c1", Engine: "redis"})
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}

	rdb := redis.NewClient(&redis.Options{Addr: fmt.Sprintf("%s:%d", res.Host, res.Port)})

	if err := rdb.Set(ctx, "greeting", "cloudemu", 0).Err(); err != nil {
		t.Fatalf("SET: %v", err)
	}

	got, err := rdb.Get(ctx, "greeting").Result()
	if err != nil {
		t.Fatalf("GET: %v", err)
	}

	if got != "cloudemu" {
		t.Fatalf("round-trip mismatch: got %q", got)
	}

	if n, err := rdb.Incr(ctx, "counter").Result(); err != nil || n != 1 {
		t.Fatalf("INCR: n=%d err=%v", n, err)
	}

	_ = rdb.Close()

	if err := eng.Deprovision(ctx, "c1"); err != nil {
		t.Fatalf("Deprovision: %v", err)
	}

	gone := redis.NewClient(&redis.Options{Addr: fmt.Sprintf("%s:%d", res.Host, res.Port)})
	defer gone.Close()

	if err := gone.Ping(ctx).Err(); err == nil {
		t.Fatal("expected connection to the deprovisioned cache to fail")
	}
}

// TestRedisOnAllAddresses: caches of an engine open to other hosts get
// neighboring ports from 6379 upwards and a loopback endpoint, so a container
// can publish them.
func TestRedisOnAllAddresses(t *testing.T) {
	eng := redisengine.NewOn("0.0.0.0")
	t.Cleanup(func() { _ = eng.Close() })

	ctx := context.Background()
	last := 0

	for _, id := range []string{"c1", "c2"} {
		res, err := eng.Provision(ctx, config.CacheProvisionRequest{CacheID: id, Engine: "redis"})
		if err != nil {
			t.Fatalf("Provision: %v", err)
		}

		if res.Host != "127.0.0.1" || res.Port < 6379 || res.Port > 6478 || res.Port <= last {
			t.Errorf("%s: endpoint %s:%d, want 127.0.0.1 and the next port from 6379 (last was %d)", id, res.Host, res.Port, last)
		}

		last = res.Port

		rdb := redis.NewClient(&redis.Options{Addr: fmt.Sprintf("%s:%d", res.Host, res.Port)})
		if err := rdb.Ping(ctx).Err(); err != nil {
			t.Errorf("%s: PING: %v", id, err)
		}

		_ = rdb.Close()
	}
}

// TestRedisLeavesOtherServersAlone: when something else holds a port on
// 127.0.0.1, as a Redis of the user does, the cache takes the next port.
func TestRedisLeavesOtherServersAlone(t *testing.T) {
	const port = 6379

	// The port may be in use already, which is the same case.
	if other, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
		t.Cleanup(func() { _ = other.Close() })
	}

	eng := redisengine.NewOn("0.0.0.0")
	t.Cleanup(func() { _ = eng.Close() })

	res, err := eng.Provision(t.Context(), config.CacheProvisionRequest{CacheID: "c1", Engine: "redis"})
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}

	if res.Port == port {
		t.Errorf("the endpoint is port %d, which belongs to another server", port)
	}
}

// TestRedisResetEngineEmptiesAndStaysUsable checks that ResetEngine stops
// every cache server, so no key survives, and that the engine still
// provisions afterwards.
func TestRedisResetEngineEmptiesAndStaysUsable(t *testing.T) {
	eng := redisengine.New()
	t.Cleanup(func() { _ = eng.Close() })

	ctx := context.Background()

	res, err := eng.Provision(ctx, config.CacheProvisionRequest{CacheID: "c1", Engine: "redis"})
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}

	addr := fmt.Sprintf("%s:%d", res.Host, res.Port)
	rdb := redis.NewClient(&redis.Options{Addr: addr})

	if err := rdb.Set(ctx, "k", "v", 0).Err(); err != nil {
		t.Fatalf("SET: %v", err)
	}

	_ = rdb.Close()

	if err := eng.ResetEngine(ctx); err != nil {
		t.Fatalf("ResetEngine: %v", err)
	}

	gone := redis.NewClient(&redis.Options{Addr: addr})
	defer gone.Close()

	if err := gone.Ping(ctx).Err(); err == nil {
		t.Fatal("the cache server still answers after ResetEngine")
	}

	again, err := eng.Provision(ctx, config.CacheProvisionRequest{CacheID: "c1", Engine: "redis"})
	if err != nil {
		t.Fatalf("Provision after ResetEngine: %v", err)
	}

	fresh := redis.NewClient(&redis.Options{Addr: fmt.Sprintf("%s:%d", again.Host, again.Port)})
	defer fresh.Close()

	if n, err := fresh.Exists(ctx, "k").Result(); err != nil || n != 0 {
		t.Fatalf("EXISTS k after ResetEngine = %d, %v; want 0", n, err)
	}
}
