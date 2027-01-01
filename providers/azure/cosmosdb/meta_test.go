package cosmosdb

import (
	"context"
	"encoding/json"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

func TestScriptLifecycle(t *testing.T) {
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := config.NewFakeClock(start)
	s := NewMeta(clock)
	sp := &driver.CosmosScript{ID: "sp1", Body: "function () {}"}

	got, created, err := s.PutScript("acc/db/c", driver.CosmosScriptStoredProcedure, sp, driver.CosmosScriptCreate)
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, int64(1), got.Version)
	assert.Equal(t, start.Unix(), got.TS)

	clock.Advance(time.Minute)

	_, _, err = s.PutScript("acc/db/c", driver.CosmosScriptStoredProcedure, sp, driver.CosmosScriptCreate)
	assert.True(t, cerrors.IsAlreadyExists(err))

	got, err = s.GetScript("acc/db/c", driver.CosmosScriptStoredProcedure, "sp1")
	require.NoError(t, err)
	assert.Equal(t, start.Unix(), got.TS, "a rejected create does not move the write time")

	got, created, err = s.PutScript("acc/db/c", driver.CosmosScriptStoredProcedure, sp, driver.CosmosScriptReplace)
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, int64(2), got.Version)
	assert.Equal(t, clock.Now().Unix(), got.TS)

	_, _, err = s.PutScript("acc/db/c", driver.CosmosScriptUDF, &driver.CosmosScript{ID: "u1", Body: "x"}, driver.CosmosScriptReplace)
	assert.True(t, cerrors.IsNotFound(err))

	// Same id, different family: separate resources.
	_, _, err = s.PutScript("acc/db/c", driver.CosmosScriptUDF, &driver.CosmosScript{ID: "sp1", Body: "x"}, driver.CosmosScriptUpsert)
	require.NoError(t, err)
	assert.Len(t, s.ListScripts("acc/db/c", driver.CosmosScriptStoredProcedure), 1)
	assert.Len(t, s.ListScripts("acc/db/c", driver.CosmosScriptUDF), 1)

	require.NoError(t, s.DeleteScript("acc/db/c", driver.CosmosScriptStoredProcedure, "sp1"))
	_, err = s.GetScript("acc/db/c", driver.CosmosScriptStoredProcedure, "sp1")
	assert.True(t, cerrors.IsNotFound(err))

	s.DeleteContainer("acc/db/c")
	assert.Empty(t, s.ListScripts("acc/db/c", driver.CosmosScriptUDF))
}

func TestScriptValidation(t *testing.T) {
	tests := []struct {
		name string
		kind driver.CosmosScriptKind
		sc   driver.CosmosScript
	}{
		{"no id", driver.CosmosScriptStoredProcedure, driver.CosmosScript{Body: "x"}},
		{"no body", driver.CosmosScriptUDF, driver.CosmosScript{ID: "u"}},
		{"bad trigger type", driver.CosmosScriptTrigger, driver.CosmosScript{ID: "t", Body: "x", TriggerType: "During", TriggerOperation: "All"}},
		{"bad trigger op", driver.CosmosScriptTrigger, driver.CosmosScript{ID: "t", Body: "x", TriggerType: "Pre", TriggerOperation: "Read"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := newTestMock().Meta().PutScript("db/c", tc.kind, &tc.sc, driver.CosmosScriptCreate)
			assert.True(t, cerrors.IsInvalidArgument(err), "got %v", err)
		})
	}
}

// TestMetaSnapshotRoundTrip checks that databases, offers, container settings,
// RBAC and scripts survive a provider snapshot and restore.
func TestMetaSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()
	meta := src.Meta()
	ttl := int32(60)
	analyticalTTL := int32(-1)
	conflict := map[string]any{"mode": "LastWriterWins", "conflictResolutionPath": "/_ts"}
	computed := []map[string]any{{"name": "cp", "query": "SELECT VALUE LOWER(c.name) FROM c"}}
	vector := map[string]any{"vectorEmbeddings": []any{map[string]any{"path": "/v", "dataType": "float32"}}}
	fullText := map[string]any{"defaultLanguage": "en-US"}
	geospatial := map[string]any{"type": "Geometry"}

	meta.RegisterDatabase("acc1/db1")
	meta.SetOffer("acc1/db1/c1", driver.CosmosOffer{Autoscale: true, AutoscaleMax: 4000})
	meta.SetContainerSettings("acc1/db1/c1", driver.CosmosContainerSettings{
		DefaultTTL: &ttl, UniqueKeys: [][]string{{"/email"}}, IndexingPolicy: map[string]any{"indexingMode": "consistent"},
		ConflictResolutionPolicy: conflict, ComputedProperties: computed, VectorEmbeddingPolicy: vector,
		FullTextPolicy: fullText, GeospatialConfig: geospatial, AnalyticalStorageTTL: &analyticalTTL,
	})
	meta.SetMongoSettings("acc1/db1/m1", driver.CosmosMongoCollectionSettings{
		ShardKey: map[string]string{"k": "Hash"}, Indexes: json.RawMessage(`[{"key":{"keys":["_id"]}}]`),
	})
	_, _, err := meta.PutRoleDefinition("acc1", testAccountID, customRole())
	require.NoError(t, err)
	_, _, err = meta.PutScript("acc1/db1/c1", driver.CosmosScriptTrigger,
		&driver.CosmosScript{ID: "t1", Body: "x", TriggerType: "Pre", TriggerOperation: "Create"}, driver.CosmosScriptCreate)
	require.NoError(t, err)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	got := dst.Meta()
	assert.True(t, got.DatabaseExists("acc1/db1"))

	offer, ok := got.Offer("acc1/db1/c1")
	require.True(t, ok)
	assert.Equal(t, int32(4000), offer.AutoscaleMax)

	cs := got.ContainerSettings("acc1/db1/c1")
	require.NotNil(t, cs.DefaultTTL)
	assert.Equal(t, ttl, *cs.DefaultTTL)
	assert.Equal(t, [][]string{{"/email"}}, cs.UniqueKeys)
	assert.Equal(t, "consistent", cs.IndexingPolicy["indexingMode"])
	assert.Equal(t, conflict, cs.ConflictResolutionPolicy)
	assert.Equal(t, computed, cs.ComputedProperties)
	assert.Equal(t, vector, cs.VectorEmbeddingPolicy)
	assert.Equal(t, fullText, cs.FullTextPolicy)
	assert.Equal(t, geospatial, cs.GeospatialConfig)
	require.NotNil(t, cs.AnalyticalStorageTTL)
	assert.Equal(t, analyticalTTL, *cs.AnalyticalStorageTTL)

	ms, ok := got.MongoSettings("acc1/db1/m1")
	require.True(t, ok)
	assert.Equal(t, "Hash", ms.ShardKey["k"])
	assert.JSONEq(t, `[{"key":{"keys":["_id"]}}]`, string(ms.Indexes))

	_, err = got.GetRoleDefinition("acc1", testAccountID, testRoleID)
	require.NoError(t, err)

	sc, err := got.GetScript("acc1/db1/c1", driver.CosmosScriptTrigger, "t1")
	require.NoError(t, err)
	assert.Equal(t, "Pre", sc.TriggerType)
}

func TestMetaPurgeAccount(t *testing.T) {
	s := newTestMock().Meta()
	s.RegisterDatabase("acc1/db1")
	s.RegisterDatabase("acc10/db1")
	s.SetOffer("acc1/db1", driver.CosmosOffer{Throughput: 400})
	s.SetOffer("acc10/db1", driver.CosmosOffer{Throughput: 400})

	s.PurgeAccount("acc1")
	s.PurgeAccount("")

	assert.False(t, s.DatabaseExists("acc1/db1"))
	assert.True(t, s.DatabaseExists("acc10/db1"))
	_, ok := s.Offer("acc10/db1")
	assert.True(t, ok)
	assert.Equal(t, []string{"acc10/db1"}, s.OfferKeys())
}

func TestOfferUpdatedAtUsesClock(t *testing.T) {
	m := newTestMock()

	stored := m.Meta().SetOffer("acc1/db1/c1", driver.CosmosOffer{Throughput: 400})

	offer, ok := m.Meta().Offer("acc1/db1/c1")
	require.True(t, ok)
	assert.Equal(t, m.opts.Clock.Now().UTC(), offer.UpdatedAt)
	assert.Equal(t, offer, stored)

	// A Meta built without a clock keeps no write time.
	bare := NewMeta(nil)
	bare.SetOffer("k", driver.CosmosOffer{Throughput: 400})

	offer, _ = bare.Offer("k")
	assert.True(t, offer.UpdatedAt.IsZero())
}

// TestResourceWriteTimes checks when the write time of a database and a
// container moves: on a create and a replace, not on a rejected create, an
// offer write or an item write.
func TestResourceWriteTimes(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := config.NewFakeClock(start)
	m := New(config.NewOptions(config.WithClock(clock)))
	meta := m.Meta()

	require.True(t, meta.RegisterDatabase("acc1/db1"))
	require.NoError(t, m.CreateTable(ctx, driver.TableConfig{Name: "acc1/db1/c1", PartitionKey: "id"}))

	tick := func() time.Time {
		clock.Advance(time.Hour)
		return clock.Now()
	}

	tick()
	assert.False(t, meta.RegisterDatabase("acc1/db1"))
	assert.True(t, cerrors.IsAlreadyExists(m.CreateTable(ctx, driver.TableConfig{Name: "acc1/db1/c1"})))
	meta.SetOffer("acc1/db1", driver.CosmosOffer{Throughput: 400})
	meta.SetOffer("acc1/db1/c1", driver.CosmosOffer{Throughput: 400})
	require.NoError(t, m.PutItem(ctx, "acc1/db1/c1", map[string]any{"id": "d1"}))
	assert.Equal(t, start, meta.DatabaseUpdatedAt("acc1/db1"))
	assert.Equal(t, start, meta.ContainerUpdatedAt("acc1/db1/c1"))

	replaced := tick()
	meta.PutDatabase("acc1/db1")
	assert.Equal(t, replaced, meta.DatabaseUpdatedAt("acc1/db1"))
	assert.Equal(t, start, meta.ContainerUpdatedAt("acc1/db1/c1"))

	replaced = tick()
	meta.SetContainerSettings("acc1/db1/c1", driver.CosmosContainerSettings{})
	assert.Equal(t, replaced, meta.ContainerUpdatedAt("acc1/db1/c1"))

	replaced = tick()
	meta.SetMongoSettings("acc1/db1/c1", driver.CosmosMongoCollectionSettings{})
	assert.Equal(t, replaced, meta.ContainerUpdatedAt("acc1/db1/c1"))

	tick()
	require.NoError(t, m.DeleteTable(ctx, "acc1/db1/c1"))
	assert.True(t, meta.ContainerUpdatedAt("acc1/db1/c1").IsZero())
}

// TestResourceWriteTimesSurviveRestore restores into a provider whose clock is
// later: every write time is the saved one.
func TestResourceWriteTimesSurviveRestore(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()
	written := src.opts.Clock.Now().UTC()

	src.Meta().RegisterDatabase("acc1/db1")
	src.Meta().SetOffer("acc1/db1", driver.CosmosOffer{Throughput: 400})
	require.NoError(t, src.CreateTable(ctx, driver.TableConfig{Name: "acc1/db1/c1"}))
	_, _, err := src.Meta().PutScript("acc1/db1/c1", driver.CosmosScriptUDF, &driver.CosmosScript{ID: "u1", Body: "x"}, driver.CosmosScriptCreate)
	require.NoError(t, err)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst := New(config.NewOptions(config.WithClock(config.NewFakeClock(written.Add(time.Hour)))))
	require.NoError(t, dst.Restore(ctx, data))

	meta := dst.Meta()
	assert.Equal(t, written, meta.DatabaseUpdatedAt("acc1/db1"))
	assert.Equal(t, written, meta.ContainerUpdatedAt("acc1/db1/c1"))

	offer, ok := meta.Offer("acc1/db1")
	require.True(t, ok)
	assert.Equal(t, written, offer.UpdatedAt)

	sc, err := meta.GetScript("acc1/db1/c1", driver.CosmosScriptUDF, "u1")
	require.NoError(t, err)
	assert.Equal(t, written.Unix(), sc.TS)
}

// TestPurgeAccountForgetsWriteTimes checks that an account purge, whether it
// goes through the store or the provider, leaves no container time behind.
func TestPurgeAccountForgetsWriteTimes(t *testing.T) {
	ctx := context.Background()

	for name, purge := range map[string]func(m *Mock){
		"provider": func(m *Mock) { m.PurgeAccount(context.Background(), "acc1") },
		"store and provider": func(m *Mock) {
			m.Meta().PurgeAccount("acc1")
			m.PurgeAccount(context.Background(), "acc1")
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestMock()
			for _, table := range []string{"acc1", "acc1/db1/c1", "acc10/db1/c1"} {
				require.NoError(t, m.CreateTable(ctx, driver.TableConfig{Name: table}))
			}

			purge(m)

			assert.True(t, m.Meta().ContainerUpdatedAt("acc1").IsZero())
			assert.True(t, m.Meta().ContainerUpdatedAt("acc1/db1/c1").IsZero())
			assert.False(t, m.Meta().ContainerUpdatedAt("acc10/db1/c1").IsZero())
		})
	}
}

// TestResourceWriteTimesConcurrent runs the writes and reads of the stored
// times together; it means something under -race.
func TestResourceWriteTimesConcurrent(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	var wg sync.WaitGroup

	for i := range 8 {
		wg.Go(func() {
			db := "acc1/db" + strconv.Itoa(i)
			table := db + "/c1"

			m.Meta().PutDatabase(db)
			assert.NoError(t, m.CreateTable(ctx, driver.TableConfig{Name: table}))
			m.Meta().SetContainerSettings(table, driver.CosmosContainerSettings{})

			_, err := snapshottest.Take(ctx, m, snapshot.Options{})
			assert.NoError(t, err)
			assert.False(t, m.Meta().ContainerUpdatedAt(table).IsZero())
			assert.False(t, m.Meta().DatabaseUpdatedAt(db).IsZero())
			assert.NoError(t, m.DeleteTable(ctx, table))
		})
	}

	wg.Wait()
}
