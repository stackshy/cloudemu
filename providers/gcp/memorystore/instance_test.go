package memorystore

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/gcp/gcs"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateValidatesTierAndVersion(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()

	_, err := m.CreateCache(ctx, driver.CacheConfig{Name: "a", NodeType: "BOGUS"})
	assert.True(t, errors.IsInvalidArgument(err), "tier: %v", err)

	_, err = m.CreateCache(ctx, driver.CacheConfig{Name: "a", EngineVersion: "REDIS_9_9"})
	assert.True(t, errors.IsInvalidArgument(err), "version: %v", err)

	_, err = m.GetCache(ctx, "a")
	assert.True(t, errors.IsNotFound(err), "a rejected create must store nothing: %v", err)
}

func TestUpgradeRedisVersion(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()
	createTestCache(t, m, "a")

	for _, bad := range []string{"", "REDIS_5_0", "REDIS_6_X", "REDIS_9_9"} {
		_, err := m.UpgradeRedisVersion(ctx, "a", bad)
		assert.True(t, errors.IsInvalidArgument(err), "%q: %v", bad, err)
	}

	info, err := m.UpgradeRedisVersion(ctx, "a", "REDIS_7_2")
	require.NoError(t, err)
	assert.Equal(t, "REDIS_7_2", info.EngineVersion)

	_, err = m.UpgradeRedisVersion(ctx, "missing", "REDIS_7_0")
	assert.True(t, errors.IsNotFound(err))
}

func TestFailover(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()
	createTestCache(t, m, "basic")

	_, err := m.FailoverCache(ctx, "basic", "")
	assert.True(t, errors.IsFailedPrecondition(err), "%v", err)

	_, err = m.CreateCache(ctx, driver.CacheConfig{Name: "ha", NodeType: "STANDARD_HA"})
	require.NoError(t, err)

	info, err := m.FailoverCache(ctx, "ha", "FORCE_DATA_LOSS")
	require.NoError(t, err)
	assert.True(t, info.FailedOver)

	info, err = m.FailoverCache(ctx, "ha", "")
	require.NoError(t, err)
	assert.False(t, info.FailedOver)

	_, err = m.FailoverCache(ctx, "ha", "SOMETIMES")
	assert.True(t, errors.IsInvalidArgument(err))
}

func TestAuthString(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()
	on, off := true, false

	createTestCache(t, m, "a")

	got, err := m.AuthString(ctx, "a")
	require.NoError(t, err)
	assert.Empty(t, got)

	_, err = m.UpdateCache(ctx, driver.CacheConfig{Name: "a", AuthEnabled: &on})
	require.NoError(t, err)

	first, err := m.AuthString(ctx, "a")
	require.NoError(t, err)
	assert.NotEmpty(t, first)

	_, err = m.UpdateCache(ctx, driver.CacheConfig{Name: "a", AuthEnabled: &on})
	require.NoError(t, err)

	again, err := m.AuthString(ctx, "a")
	require.NoError(t, err)
	assert.Equal(t, first, again)

	_, err = m.UpdateCache(ctx, driver.CacheConfig{Name: "a", AuthEnabled: &off})
	require.NoError(t, err)

	got, err = m.AuthString(ctx, "a")
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestExportImport(t *testing.T) {
	m, _ := newTestMock()
	store := gcs.New(config.NewOptions())
	m.SetStorage(store)

	ctx := context.Background()
	createTestCache(t, m, "src")
	createTestCache(t, m, "dst")
	require.NoError(t, m.Set(ctx, "src", "k", []byte("v"), 0))
	require.NoError(t, m.Set(ctx, "dst", "stale", []byte("x"), 0))

	_, err := m.ExportCache(ctx, "src", "gs://nope/dump.rdb")
	assert.True(t, errors.IsNotFound(err), "missing bucket: %v", err)

	require.NoError(t, store.CreateBucket(ctx, "backups"))

	_, err = m.ExportCache(ctx, "src", "backups/dump.rdb")
	assert.True(t, errors.IsInvalidArgument(err), "uri without gs://: %v", err)

	_, err = m.ExportCache(ctx, "src", "gs://backups/dump.rdb")
	require.NoError(t, err)

	_, err = m.ImportCache(ctx, "dst", "gs://backups/dump.rdb")
	require.NoError(t, err)

	item, err := m.Get(ctx, "dst", "k")
	require.NoError(t, err)
	assert.Equal(t, "v", string(item.Value))

	_, err = m.Get(ctx, "dst", "stale")
	assert.True(t, errors.IsNotFound(err), "import overwrites the data")

	_, err = m.ImportCache(ctx, "dst", "gs://backups/absent.rdb")
	assert.True(t, errors.IsNotFound(err))

	require.NoError(t, store.PutObject(ctx, "backups", "notes.txt", []byte("hello"), "text/plain", nil))

	_, err = m.ImportCache(ctx, "dst", "gs://backups/notes.txt")
	assert.True(t, errors.IsInvalidArgument(err), "not an RDB file: %v", err)
}

func TestRescheduleMaintenance(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()
	createTestCache(t, m, "a")

	_, err := m.RescheduleMaintenance(ctx, "a", "LATER", "")
	assert.True(t, errors.IsInvalidArgument(err))

	_, err = m.RescheduleMaintenance(ctx, "a", "SPECIFIC_TIME", "")
	assert.True(t, errors.IsInvalidArgument(err))

	_, err = m.RescheduleMaintenance(ctx, "a", "IMMEDIATE", "")
	assert.True(t, errors.IsFailedPrecondition(err))

	_, err = m.RescheduleMaintenance(ctx, "missing", "IMMEDIATE", "")
	assert.True(t, errors.IsNotFound(err))
}

// TestInstanceVerbsDuringSettleWindow: create already reported its operation
// done, so a verb right after it works and starts its own transient state.
func TestInstanceVerbsDuringSettleWindow(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(fc), config.WithAsyncSettle()))
	ctx := context.Background()
	createTestCache(t, m, "a")

	got, err := m.GetCache(ctx, "a")
	require.NoError(t, err)
	assert.Equal(t, stateCreating, got.Status)

	info, err := m.UpgradeRedisVersion(ctx, "a", "REDIS_7_2")
	require.NoError(t, err)
	assert.Equal(t, "UPDATING", info.Status)
}

func TestMaintenancePolicy(t *testing.T) {
	m, fc := newTestMock()
	ctx := context.Background()
	window := driver.RedisMaintenanceWindow{Day: "MONDAY", Hours: 3}

	for name, bad := range map[string]*driver.RedisMaintenancePolicy{
		"no window":   {Description: "d"},
		"two windows": {WeeklyWindows: []driver.RedisMaintenanceWindow{window, window}},
		"bad day":     {WeeklyWindows: []driver.RedisMaintenanceWindow{{Day: "FUNDAY"}}},
		"bad hour":    {WeeklyWindows: []driver.RedisMaintenanceWindow{{Day: "MONDAY", Hours: 24}}},
		"long text": {
			Description:   strings.Repeat("x", 513),
			WeeklyWindows: []driver.RedisMaintenanceWindow{window},
		},
	} {
		_, err := m.CreateCache(ctx, driver.CacheConfig{Name: "a", MaintenancePolicy: bad})
		assert.True(t, errors.IsInvalidArgument(err), "%s: %v", name, err)
	}

	created, err := m.CreateCache(ctx, driver.CacheConfig{
		Name:              "a",
		MaintenancePolicy: &driver.RedisMaintenancePolicy{WeeklyWindows: []driver.RedisMaintenanceWindow{window}},
	})
	require.NoError(t, err)
	require.NotNil(t, created.MaintenancePolicy)

	// A caller changing its copy must not reach the stored policy.
	created.MaintenancePolicy.WeeklyWindows[0].Day = "SUNDAY"

	fc.Advance(time.Hour)

	window.Hours = 4
	updated, err := m.UpdateCache(ctx, driver.CacheConfig{
		Name:              "a",
		MaintenancePolicy: &driver.RedisMaintenancePolicy{WeeklyWindows: []driver.RedisMaintenanceWindow{window}},
	})
	require.NoError(t, err)
	assert.Equal(t, window, updated.MaintenancePolicy.WeeklyWindows[0])
	assert.Equal(t, created.MaintenancePolicy.CreateTime, updated.MaintenancePolicy.CreateTime)
	assert.NotEqual(t, updated.MaintenancePolicy.CreateTime, updated.MaintenancePolicy.UpdateTime)

	kept, err := m.UpdateCache(ctx, driver.CacheConfig{Name: "a"})
	require.NoError(t, err)
	assert.NotNil(t, kept.MaintenancePolicy)

	removed, err := m.UpdateCache(ctx, driver.CacheConfig{Name: "a", MaintenancePolicy: &driver.RedisMaintenancePolicy{}})
	require.NoError(t, err)
	assert.Nil(t, removed.MaintenancePolicy)
}

func TestRedisSpecRules(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()

	info, err := m.CreateCache(ctx, driver.CacheConfig{Name: "lib"})
	require.NoError(t, err)
	assert.Equal(t, &driver.RedisSpec{
		MemorySizeGB: 1, ReadReplicasMode: readReplicasDisabled,
		Persistence:     &driver.RedisPersistence{Mode: persistenceDisabled},
		ReservedIPRange: info.Redis.ReservedIPRange,
	}, info.Redis)
	assert.Regexp(t, `^10\.\d+\.\d+\.0/29$`, info.Redis.ReservedIPRange)

	_, err = m.UpdateCache(ctx, driver.CacheConfig{Name: "lib", NodeType: tierStandardHA})
	assert.True(t, errors.IsInvalidArgument(err), "tier change: %v", err)

	rr := &driver.RedisSpec{MemorySizeGB: 5, ReadReplicasMode: readReplicasEnabled}
	info, err = m.CreateCache(ctx, driver.CacheConfig{Name: "rr", NodeType: tierStandardHA, Redis: rr})
	require.NoError(t, err)
	assert.Equal(t, defaultReadReplicas, info.Redis.ReplicaCount)

	_, err = m.UpdateCache(ctx, driver.CacheConfig{Name: "rr", Redis: &driver.RedisSpec{MemorySizeGB: 5, ReplicaCount: 1}})
	assert.True(t, errors.IsInvalidArgument(err), "disable read replicas: %v", err)

	info, err = m.UpdateCache(ctx, driver.CacheConfig{Name: "rr", Redis: &driver.RedisSpec{
		MemorySizeGB: 10, ReplicaCount: 5, ReadReplicasMode: readReplicasEnabled,
	}})
	require.NoError(t, err)
	assert.Equal(t, 10, info.Redis.MemorySizeGB)

	got, err := m.GetCache(ctx, "rr")
	require.NoError(t, err)
	assert.Equal(t, 5, got.Redis.ReplicaCount)
}

// TestConcurrentCreateUpdate runs under -race: create hands back a copy of the
// stored info while updates rewrite it.
func TestConcurrentCreateUpdate(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()

	const rounds = 200

	done := make(chan struct{})

	go func() {
		defer close(done)

		for range rounds {
			_, _ = m.UpdateCache(ctx, driver.CacheConfig{Name: "race", Tags: map[string]string{"k": "v"}})
		}
	}()

	for range rounds {
		if _, err := m.CreateCache(ctx, driver.CacheConfig{Name: "race"}); err == nil {
			require.NoError(t, m.DeleteCache(ctx, "race"))
		}
	}

	<-done
}

// stubEngine follows the real-engine contract: one server per cache ID, and
// Deprovision stops it.
type stubEngine struct {
	mu          sync.Mutex
	running     map[string]bool
	provisioned int
}

func (e *stubEngine) Provision(_ context.Context, req config.CacheProvisionRequest) (config.ProvisionResult, error) {
	time.Sleep(time.Millisecond) // widen the window between concurrent creates

	e.mu.Lock()
	defer e.mu.Unlock()

	e.running[req.CacheID] = true
	e.provisioned++

	return config.ProvisionResult{Host: "127.0.0.1", Port: 6379}, nil
}

func (e *stubEngine) Deprovision(_ context.Context, cacheID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	delete(e.running, cacheID)

	return nil
}

func TestConcurrentCreateKeepsWinnersEngine(t *testing.T) {
	engine := &stubEngine{running: map[string]bool{}}
	m := New(config.NewOptions(config.WithProjectID("p"), config.WithCacheEngine(engine)))
	ctx := context.Background()

	const racers = 8

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		wins int
	)

	for range racers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			if _, err := m.CreateCache(ctx, driver.CacheConfig{Name: "dup"}); err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			} else {
				assert.True(t, errors.IsAlreadyExists(err), "%v", err)
			}
		}()
	}

	wg.Wait()

	info, err := m.GetCache(ctx, "dup")
	require.NoError(t, err)
	assert.Equal(t, 1, wins)
	assert.Equal(t, 1, engine.provisioned, "only the winner starts a server")
	assert.Len(t, engine.running, 1, "the winner's server is still running: %s", info.Endpoint)
}

// A full name finds an instance in its own project and location only.
func TestInstanceByFullName(t *testing.T) {
	m, _ := newTestMock()
	ctx := t.Context()

	_, err := m.CreateCache(ctx, driver.CacheConfig{Name: "c", Engine: "redis", Tags: map[string]string{driver.RedisLocationTag: "europe-west4"}})
	require.NoError(t, err)

	const own, foreign = "projects/test-project/locations/europe-west4/instances/c", "projects/test-project/locations/us-east1/instances/c"

	for name, call := range map[string]func(name string) error{
		"get":      func(name string) error { _, err := m.GetCache(ctx, name); return err },
		"update":   func(name string) error { _, err := m.UpdateCache(ctx, driver.CacheConfig{Name: name}); return err },
		"upgrade":  func(name string) error { _, err := m.UpgradeRedisVersion(ctx, name, "REDIS_7_2"); return err },
		"auth":     func(name string) error { _, err := m.AuthString(ctx, name); return err },
		"failover": func(name string) error { _, err := m.FailoverCache(ctx, name, ""); return err },
		"delete":   func(name string) error { return m.DeleteCache(ctx, name) },
	} {
		err := call(foreign)
		assert.True(t, errors.IsNotFound(err), "%s: %v", name, err)
		assert.Equal(t, "instance "+foreign+" not found", errors.Message(err), name)
	}

	_, err = m.GetCache(ctx, own)
	require.NoError(t, err)
	require.NoError(t, m.DeleteCache(ctx, own))

	_, err = m.GetCache(ctx, "c")
	assert.True(t, errors.IsNotFound(err), "%v", err)
}

func TestCreateDefaultsTierWithRedisSpec(t *testing.T) {
	m, _ := newTestMock()
	info, err := m.CreateCache(t.Context(), driver.CacheConfig{Name: "c", Redis: &driver.RedisSpec{MemorySizeGB: 1}})
	require.NoError(t, err)
	assert.Equal(t, tierBasic, info.NodeType)
}
