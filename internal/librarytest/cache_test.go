package librarytest

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Integration Tests: Cache (AWS ElastiCache, Azure Cache, GCP Memorystore)
func TestAWSElastiCacheOperations(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()
	testCacheWithDriver(t, ctx, p.ElastiCache)
}

func TestAzureCacheOperations(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()
	testCacheWithDriver(t, ctx, p.Cache)
}

func TestGCPMemorystoreOperations(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()
	testCacheWithDriver(t, ctx, p.Memorystore)
}

func testCacheWithDriver(t *testing.T, ctx context.Context, d cachedriver.Cache) {
	t.Helper()

	// Create cache
	info, err := d.CreateCache(ctx, cachedriver.CacheConfig{
		Name:   "session-cache",
		Engine: "redis",
	})
	if err != nil {
		t.Fatalf("CreateCache: %v", err)
	}
	if info.Name == "" {
		t.Error("expected non-empty cache name")
	}
	if info.Endpoint == "" {
		t.Error("expected non-empty endpoint")
	}

	// Set values
	if err := d.Set(ctx, "session-cache", "user:1:session", []byte("token-abc"), 0); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if err := d.Set(ctx, "session-cache", "user:2:session", []byte("token-def"), 0); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if err := d.Set(ctx, "session-cache", "config:app", []byte("settings"), 0); err != nil {
		t.Fatalf("Set: %v", err)
	}

	// Get value
	item, err := d.Get(ctx, "session-cache", "user:1:session")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if string(item.Value) != "token-abc" {
		t.Errorf("expected 'token-abc', got %q", string(item.Value))
	}

	// Keys with glob pattern (middle wildcard)
	keys, err := d.Keys(ctx, "session-cache", "user:*:session")
	if err != nil {
		t.Fatalf("Keys: %v", err)
	}
	if len(keys) != 2 {
		t.Errorf("expected 2 keys matching 'user:*:session', got %d: %v", len(keys), keys)
	}

	// Keys with prefix pattern
	allKeys, err := d.Keys(ctx, "session-cache", "*")
	if err != nil {
		t.Fatalf("Keys(*): %v", err)
	}
	if len(allKeys) != 3 {
		t.Errorf("expected 3 total keys, got %d", len(allKeys))
	}

	// Delete key
	if err := d.Delete(ctx, "session-cache", "user:1:session"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	_, err = d.Get(ctx, "session-cache", "user:1:session")
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound after delete, got %v", err)
	}

	// FlushAll
	if err := d.FlushAll(ctx, "session-cache"); err != nil {
		t.Fatalf("FlushAll: %v", err)
	}
	remainingKeys, _ := d.Keys(ctx, "session-cache", "*")
	if len(remainingKeys) != 0 {
		t.Errorf("expected 0 keys after flush, got %d", len(remainingKeys))
	}

	// List caches
	caches, err := d.ListCaches(ctx, scope.Scope{})
	if err != nil {
		t.Fatalf("ListCaches: %v", err)
	}
	if len(caches) != 1 {
		t.Errorf("expected 1 cache, got %d", len(caches))
	}

	// Delete cache
	if err := d.DeleteCache(ctx, "session-cache"); err != nil {
		t.Fatalf("DeleteCache: %v", err)
	}
	_, err = d.GetCache(ctx, "session-cache")
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound, got %v", err)
	}
}

// Integration Tests: CacheInfo Tags Persistence
func TestCacheTagsPersistence(t *testing.T) {
	ctx := context.Background()

	providers := []struct {
		name string
		d    cachedriver.Cache
	}{
		{"aws/elasticache", cloudemu.NewAWS().ElastiCache},
		{"azure/cache", cloudemu.NewAzure().Cache},
		{"gcp/memorystore", cloudemu.NewGCP().Memorystore},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			tags := map[string]string{"env": "production", "team": "platform", "cost-center": "eng-42"}

			info, err := p.d.CreateCache(ctx, cachedriver.CacheConfig{
				Name:   "tagged-cache",
				Engine: "redis",
				Tags:   tags,
			})
			if err != nil {
				t.Fatalf("CreateCache: %v", err)
			}

			// Verify all tags are present in the returned CacheInfo
			for k, v := range tags {
				if info.Tags[k] != v {
					t.Errorf("CreateCache: expected tag %s=%s, got %q", k, v, info.Tags[k])
				}
			}

			// Verify tags survive GetCache round-trip
			got, err := p.d.GetCache(ctx, "tagged-cache")
			if err != nil {
				t.Fatalf("GetCache: %v", err)
			}
			for k, v := range tags {
				if got.Tags[k] != v {
					t.Errorf("GetCache: expected tag %s=%s, got %q", k, v, got.Tags[k])
				}
			}

			// Verify tags appear in ListCaches
			caches, err := p.d.ListCaches(ctx, scope.Scope{})
			if err != nil {
				t.Fatalf("ListCaches: %v", err)
			}
			if len(caches) != 1 {
				t.Fatalf("expected 1 cache, got %d", len(caches))
			}
			for k, v := range tags {
				if caches[0].Tags[k] != v {
					t.Errorf("ListCaches: expected tag %s=%s, got %q", k, v, caches[0].Tags[k])
				}
			}

			// Verify tag isolation (modifying original map doesn't affect stored tags)
			tags["env"] = "modified"
			got2, _ := p.d.GetCache(ctx, "tagged-cache")
			if got2.Tags["env"] != "production" {
				t.Error("tag isolation broken: modifying input map affected stored tags")
			}

			// Verify empty tags work fine
			info2, err := p.d.CreateCache(ctx, cachedriver.CacheConfig{Name: "no-tags-cache"})
			if err != nil {
				t.Fatalf("CreateCache (no tags): %v", err)
			}
			if info2.Tags == nil {
				t.Error("expected non-nil empty tags map")
			}
			if len(info2.Tags) != 0 {
				t.Errorf("expected 0 tags, got %d", len(info2.Tags))
			}
		})
	}
}

func TestCacheExpireAndPersistAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	_, err := p.ElastiCache.CreateCache(ctx, cachedriver.CacheConfig{Name: "c1"})
	if err != nil {
		t.Fatal(err)
	}

	if err := p.ElastiCache.Set(ctx, "c1", "k1", []byte("val"), 0); err != nil {
		t.Fatal(err)
	}

	ttl, err := p.ElastiCache.GetTTL(ctx, "c1", "k1")
	if err != nil {
		t.Fatal(err)
	}

	if ttl != -1 {
		t.Errorf("expected TTL -1, got %v", ttl)
	}

	if err := p.ElastiCache.Expire(ctx, "c1", "k1", 1*time.Hour); err != nil {
		t.Fatal(err)
	}

	ttl, err = p.ElastiCache.GetTTL(ctx, "c1", "k1")
	if err != nil {
		t.Fatal(err)
	}

	if ttl <= 0 {
		t.Errorf("expected positive TTL, got %v", ttl)
	}

	if err := p.ElastiCache.Persist(ctx, "c1", "k1"); err != nil {
		t.Fatal(err)
	}

	ttl, err = p.ElastiCache.GetTTL(ctx, "c1", "k1")
	if err != nil {
		t.Fatal(err)
	}

	if ttl != -1 {
		t.Errorf("expected TTL -1 after Persist, got %v", ttl)
	}
}

func TestCacheExpireAndPersistAzure(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()

	_, err := p.Cache.CreateCache(ctx, cachedriver.CacheConfig{Name: "c1"})
	if err != nil {
		t.Fatal(err)
	}

	if err := p.Cache.Set(ctx, "c1", "k1", []byte("val"), 0); err != nil {
		t.Fatal(err)
	}

	if err := p.Cache.Expire(ctx, "c1", "k1", 1*time.Hour); err != nil {
		t.Fatal(err)
	}

	ttl, err := p.Cache.GetTTL(ctx, "c1", "k1")
	if err != nil {
		t.Fatal(err)
	}

	if ttl <= 0 {
		t.Errorf("expected positive TTL, got %v", ttl)
	}

	if err := p.Cache.Persist(ctx, "c1", "k1"); err != nil {
		t.Fatal(err)
	}

	ttl, err = p.Cache.GetTTL(ctx, "c1", "k1")
	if err != nil {
		t.Fatal(err)
	}

	if ttl != -1 {
		t.Errorf("expected TTL -1 after Persist, got %v", ttl)
	}
}

func TestCacheExpireAndPersistGCP(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()

	_, err := p.Memorystore.CreateCache(ctx, cachedriver.CacheConfig{Name: "c1"})
	if err != nil {
		t.Fatal(err)
	}

	if err := p.Memorystore.Set(ctx, "c1", "k1", []byte("val"), 0); err != nil {
		t.Fatal(err)
	}

	if err := p.Memorystore.Expire(ctx, "c1", "k1", 1*time.Hour); err != nil {
		t.Fatal(err)
	}

	ttl, err := p.Memorystore.GetTTL(ctx, "c1", "k1")
	if err != nil {
		t.Fatal(err)
	}

	if ttl <= 0 {
		t.Errorf("expected positive TTL, got %v", ttl)
	}

	if err := p.Memorystore.Persist(ctx, "c1", "k1"); err != nil {
		t.Fatal(err)
	}

	ttl, err = p.Memorystore.GetTTL(ctx, "c1", "k1")
	if err != nil {
		t.Fatal(err)
	}

	if ttl != -1 {
		t.Errorf("expected TTL -1 after Persist, got %v", ttl)
	}
}

func TestCacheIncrDecrAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	_, err := p.ElastiCache.CreateCache(ctx, cachedriver.CacheConfig{Name: "c1"})
	if err != nil {
		t.Fatal(err)
	}

	val, err := p.ElastiCache.Incr(ctx, "c1", "counter")
	if err != nil {
		t.Fatal(err)
	}

	if val != 1 {
		t.Errorf("expected 1, got %d", val)
	}

	val, err = p.ElastiCache.IncrBy(ctx, "c1", "counter", 9)
	if err != nil {
		t.Fatal(err)
	}

	if val != 10 {
		t.Errorf("expected 10, got %d", val)
	}

	val, err = p.ElastiCache.Decr(ctx, "c1", "counter")
	if err != nil {
		t.Fatal(err)
	}

	if val != 9 {
		t.Errorf("expected 9, got %d", val)
	}

	val, err = p.ElastiCache.DecrBy(ctx, "c1", "counter", 4)
	if err != nil {
		t.Fatal(err)
	}

	if val != 5 {
		t.Errorf("expected 5, got %d", val)
	}

	item, err := p.ElastiCache.Get(ctx, "c1", "counter")
	if err != nil {
		t.Fatal(err)
	}

	if string(item.Value) != "5" {
		t.Errorf("expected '5', got %q", string(item.Value))
	}
}

func TestCacheIncrDecrAzure(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()

	_, err := p.Cache.CreateCache(ctx, cachedriver.CacheConfig{Name: "c1"})
	if err != nil {
		t.Fatal(err)
	}

	val, err := p.Cache.Incr(ctx, "c1", "counter")
	if err != nil {
		t.Fatal(err)
	}

	if val != 1 {
		t.Errorf("expected 1, got %d", val)
	}

	val, err = p.Cache.IncrBy(ctx, "c1", "counter", 9)
	if err != nil {
		t.Fatal(err)
	}

	if val != 10 {
		t.Errorf("expected 10, got %d", val)
	}

	val, err = p.Cache.Decr(ctx, "c1", "counter")
	if err != nil {
		t.Fatal(err)
	}

	if val != 9 {
		t.Errorf("expected 9, got %d", val)
	}

	val, err = p.Cache.DecrBy(ctx, "c1", "counter", 4)
	if err != nil {
		t.Fatal(err)
	}

	if val != 5 {
		t.Errorf("expected 5, got %d", val)
	}
}

func TestCacheIncrDecrGCP(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()

	_, err := p.Memorystore.CreateCache(ctx, cachedriver.CacheConfig{Name: "c1"})
	if err != nil {
		t.Fatal(err)
	}

	val, err := p.Memorystore.Incr(ctx, "c1", "counter")
	if err != nil {
		t.Fatal(err)
	}

	if val != 1 {
		t.Errorf("expected 1, got %d", val)
	}

	val, err = p.Memorystore.IncrBy(ctx, "c1", "counter", 9)
	if err != nil {
		t.Fatal(err)
	}

	if val != 10 {
		t.Errorf("expected 10, got %d", val)
	}

	val, err = p.Memorystore.Decr(ctx, "c1", "counter")
	if err != nil {
		t.Fatal(err)
	}

	if val != 9 {
		t.Errorf("expected 9, got %d", val)
	}

	val, err = p.Memorystore.DecrBy(ctx, "c1", "counter", 4)
	if err != nil {
		t.Fatal(err)
	}

	if val != 5 {
		t.Errorf("expected 5, got %d", val)
	}
}
