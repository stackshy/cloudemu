package cache

import (
	"cmp"
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	driver "github.com/stackshy/cloudemu/v2/services/cache/driver"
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
	eng := &recordingCacheEngine{host: "127.0.0.1", port: 6401}
	m := New(config.NewOptions(config.WithCacheEngine(eng)))
	ctx := context.Background()
	info, err := m.CreateCache(ctx, driver.CacheConfig{Name: "c1", Engine: "redis"})
	if err != nil {
		t.Fatalf("CreateCache: %v", err)
	}
	if info.Endpoint != "127.0.0.1:6401" || eng.prov != 1 {
		t.Fatalf("endpoint=%q prov=%d", info.Endpoint, eng.prov)
	}
	if err := m.DeleteCache(ctx, "c1"); err != nil {
		t.Fatalf("DeleteCache: %v", err)
	}
	if eng.deprov != 1 {
		t.Fatalf("expected 1 deprovision, got %d", eng.deprov)
	}
}

// slowCacheEngine takes long enough to start a server for two creates to overlap.
type slowCacheEngine struct{ recordingCacheEngine }

func (*slowCacheEngine) Provision(context.Context, config.CacheProvisionRequest) (config.ProvisionResult, error) {
	time.Sleep(50 * time.Millisecond)
	return config.ProvisionResult{}, nil
}

// TestOverlappingCreatesOfOneName checks that only one of two creates wins when
// their names differ in case alone.
func TestOverlappingCreatesOfOneName(t *testing.T) {
	m := New(config.NewOptions(config.WithCacheEngine(&slowCacheEngine{})))
	names := []string{"red1", "RED1"}
	errs := make([]error, len(names))

	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() { _, errs[i] = m.CreateCache(context.Background(), driver.CacheConfig{Name: name}) })
	}

	wg.Wait()

	if (errs[0] == nil) == (errs[1] == nil) || !errors.IsAlreadyExists(cmp.Or(errs[0], errs[1])) {
		t.Errorf("creates = %v, want one success and one AlreadyExists", errs)
	}
}
