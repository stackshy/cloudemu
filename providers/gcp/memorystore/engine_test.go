package memorystore

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	driver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingCacheEngine struct {
	prov, deprov int
	host         string
	port         int
}

func (e *recordingCacheEngine) Provision(_ context.Context, _ config.CacheProvisionRequest) (config.ProvisionResult, error) {
	e.prov++
	return config.ProvisionResult{Host: e.host, Port: e.port}, nil
}
func (e *recordingCacheEngine) Deprovision(_ context.Context, _ string) error { e.deprov++; return nil }

func TestCreateCacheUsesEngine(t *testing.T) {
	eng := &recordingCacheEngine{host: "127.0.0.1", port: 6402}
	m := New(config.NewOptions(config.WithCacheEngine(eng)))
	ctx := context.Background()
	info, err := m.CreateCache(ctx, driver.CacheConfig{Name: "c1", Engine: "redis"})
	if err != nil {
		t.Fatalf("CreateCache: %v", err)
	}
	if info.Endpoint != "127.0.0.1:6402" || eng.prov != 1 {
		t.Fatalf("endpoint=%q prov=%d", info.Endpoint, eng.prov)
	}
	if err := m.DeleteCache(ctx, "c1"); err != nil {
		t.Fatalf("DeleteCache: %v", err)
	}
	if eng.deprov != 1 {
		t.Fatalf("expected 1 deprovision, got %d", eng.deprov)
	}
}

// overlappingEngine starts the second create after the first has claimed its
// addresses but before it publishes the cache.
type overlappingEngine struct {
	recordingCacheEngine
	duringProvision func()
}

func (e *overlappingEngine) Provision(ctx context.Context, req config.CacheProvisionRequest) (config.ProvisionResult, error) {
	if run := e.duringProvision; run != nil {
		e.duringProvision = nil
		run()
	}

	return e.recordingCacheEngine.Provision(ctx, req)
}

func TestCreateCacheReservesAliases(t *testing.T) {
	ctx := context.Background()
	short := driver.CacheConfig{Name: "same", Scope: scope.Scope{Project: "p1"}, Tags: map[string]string{driver.RedisLocationTag: "us-east1"}}
	full := driver.CacheConfig{Name: resourceName("p1", "us-east1", "same")}

	for _, tc := range []struct {
		name          string
		first, second driver.CacheConfig
		conflict      bool
	}{
		{"short first", short, full, true},
		{"full first", full, short, true},
		{"unscoped short", driver.CacheConfig{Name: "same"}, full, true},
		{"another project", short, driver.CacheConfig{Name: resourceName("p2", "us-east1", "same")}, false},
		{"another location", short, driver.CacheConfig{Name: resourceName("p1", "us-west1", "same")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := newTestMock()
			eng := &overlappingEngine{}
			m.opts.CacheEngine = eng
			eng.duringProvision = func() {
				_, err := m.CreateCache(ctx, tc.second)
				if tc.conflict {
					assert.True(t, errors.IsAlreadyExists(err), "overlapping create: %v", err)
				} else {
					assert.NoError(t, err)
				}
			}

			_, err := m.CreateCache(ctx, tc.first)
			require.NoError(t, err)
			caches, err := m.ListCaches(ctx, scope.Scope{})
			require.NoError(t, err)
			want := 2
			if tc.conflict {
				want = 1
			}
			assert.Len(t, caches, want)
			assert.Equal(t, want, eng.prov)
		})
	}
}

// resourceName is the full name of an instance.
func resourceName(project, location, id string) string {
	return "projects/" + project + "/locations/" + location + "/instances/" + id
}
