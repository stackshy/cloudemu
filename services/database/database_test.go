package database

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/metrics"
	"github.com/stackshy/cloudemu/v2/features/ratelimit"
	"github.com/stackshy/cloudemu/v2/features/recorder"
	"github.com/stackshy/cloudemu/v2/providers/aws/dynamodb"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestDriver() (driver.Database, *config.FakeClock) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"))

	return dynamodb.New(opts), fc
}

func newTestDatabase(opts ...Option) (*Database, *config.FakeClock) {
	d, fc := newTestDriver()
	return NewDatabase(d, opts...), fc
}

func setupTableWithItem(t *testing.T, db *Database) {
	t.Helper()

	ctx := context.Background()

	err := db.CreateTable(ctx, driver.TableConfig{
		Name:         "test-table",
		PartitionKey: "pk",
		SortKey:      "sk",
	})
	require.NoError(t, err)

	err = db.PutItem(ctx, "test-table", map[string]any{"pk": "user1", "sk": "item1", "data": "hello"})
	require.NoError(t, err)
}

func TestNewDatabase(t *testing.T) {
	db, _ := newTestDatabase()

	require.NotNil(t, db)
	require.NotNil(t, db.driver)
}

func TestCreateTablePortable(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	t.Run("success", func(t *testing.T) {
		err := db.CreateTable(ctx, driver.TableConfig{Name: "my-table", PartitionKey: "pk"})
		require.NoError(t, err)
	})

	t.Run("duplicate error", func(t *testing.T) {
		err := db.CreateTable(ctx, driver.TableConfig{Name: "my-table", PartitionKey: "pk"})
		require.Error(t, err)
	})
}

func TestDeleteTablePortable(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	err := db.CreateTable(ctx, driver.TableConfig{Name: "del-table", PartitionKey: "pk"})
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		delErr := db.DeleteTable(ctx, "del-table")
		require.NoError(t, delErr)
	})

	t.Run("not found", func(t *testing.T) {
		delErr := db.DeleteTable(ctx, "nonexistent")
		require.Error(t, delErr)
	})
}

func TestDescribeTablePortable(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	err := db.CreateTable(ctx, driver.TableConfig{Name: "desc-table", PartitionKey: "pk"})
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		cfg, descErr := db.DescribeTable(ctx, "desc-table")
		require.NoError(t, descErr)
		assert.Equal(t, "desc-table", cfg.Name)
	})

	t.Run("not found", func(t *testing.T) {
		_, descErr := db.DescribeTable(ctx, "nonexistent")
		require.Error(t, descErr)
	})
}

func TestListTablesPortable(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	tables, err := db.ListTables(ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, len(tables))

	err = db.CreateTable(ctx, driver.TableConfig{Name: "a", PartitionKey: "pk"})
	require.NoError(t, err)

	err = db.CreateTable(ctx, driver.TableConfig{Name: "b", PartitionKey: "pk"})
	require.NoError(t, err)

	tables, err = db.ListTables(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, len(tables))
}

func TestPutGetDeleteItemPortable(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	setupTableWithItem(t, db)

	t.Run("get existing item", func(t *testing.T) {
		item, err := db.GetItem(ctx, "test-table", map[string]any{"pk": "user1", "sk": "item1"})
		require.NoError(t, err)
		assert.Equal(t, "hello", item["data"])
	})

	t.Run("delete item", func(t *testing.T) {
		err := db.DeleteItem(ctx, "test-table", map[string]any{"pk": "user1", "sk": "item1"})
		require.NoError(t, err)

		item, _ := db.GetItem(ctx, "test-table", map[string]any{"pk": "user1", "sk": "item1"})
		assert.Nil(t, item)
	})
}

func TestQueryPortable(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	setupTableWithItem(t, db)

	result, err := db.Query(ctx, driver.QueryInput{
		Table: "test-table",
		KeyCondition: driver.KeyCondition{
			PartitionKey: "pk",
			PartitionVal: "user1",
		},
		ScanForward: true,
	})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, result.Count, 1)
}

func TestScanPortable(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	setupTableWithItem(t, db)

	result, err := db.Scan(ctx, driver.ScanInput{Table: "test-table"})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, result.Count, 1)
}

func TestWithRecorder(t *testing.T) {
	rec := recorder.New(config.RealClock{})
	db, _ := newTestDatabase(WithRecorder(rec))
	ctx := context.Background()

	err := db.CreateTable(ctx, driver.TableConfig{Name: "rec-table", PartitionKey: "pk"})
	require.NoError(t, err)

	err = db.PutItem(ctx, "rec-table", map[string]any{"pk": "k1", "data": "v"})
	require.NoError(t, err)

	_, err = db.GetItem(ctx, "rec-table", map[string]any{"pk": "k1"})
	require.NoError(t, err)

	totalCalls := rec.CallCount()
	assert.GreaterOrEqual(t, totalCalls, 3)

	createCalls := rec.CallCountFor("database", "CreateTable")
	assert.Equal(t, 1, createCalls)

	putCalls := rec.CallCountFor("database", "PutItem")
	assert.Equal(t, 1, putCalls)

	getCalls := rec.CallCountFor("database", "GetItem")
	assert.Equal(t, 1, getCalls)
}

func TestWithRecorderOnError(t *testing.T) {
	rec := recorder.New(config.RealClock{})
	db, _ := newTestDatabase(WithRecorder(rec))
	ctx := context.Background()

	_, _ = db.DescribeTable(ctx, "nonexistent")

	totalCalls := rec.CallCount()
	assert.Equal(t, 1, totalCalls)

	last := rec.LastCall()
	require.NotNil(t, last, "expected a recorded call")
	assert.NotNil(t, last.Error, "expected recorded call to have an error")
}

func TestWithMetrics(t *testing.T) {
	mc := metrics.NewCollector(config.RealClock{})
	db, _ := newTestDatabase(WithMetrics(mc))
	ctx := context.Background()

	err := db.CreateTable(ctx, driver.TableConfig{Name: "met-table", PartitionKey: "pk"})
	require.NoError(t, err)

	err = db.PutItem(ctx, "met-table", map[string]any{"pk": "k1", "data": "v"})
	require.NoError(t, err)

	_, err = db.GetItem(ctx, "met-table", map[string]any{"pk": "k1"})
	require.NoError(t, err)

	q := metrics.NewQuery(mc)

	callsCount := q.ByName("calls_total").Count()
	assert.GreaterOrEqual(t, callsCount, 3)

	durCount := q.ByName("call_duration").Count()
	assert.GreaterOrEqual(t, durCount, 3)
}

func TestWithMetricsOnError(t *testing.T) {
	mc := metrics.NewCollector(config.RealClock{})
	db, _ := newTestDatabase(WithMetrics(mc))
	ctx := context.Background()

	_, _ = db.DescribeTable(ctx, "nonexistent")

	q := metrics.NewQuery(mc)

	errCount := q.ByName("errors_total").Count()
	assert.Equal(t, 1, errCount)
}

func TestWithErrorInjection(t *testing.T) {
	inj := inject.NewInjector()
	db, _ := newTestDatabase(WithErrorInjection(inj))
	ctx := context.Background()

	injectedErr := fmt.Errorf("injected failure")
	inj.Set(inject.Rule{Service: "database", Operation: "CreateTable"}, injectedErr, inject.Always{})

	err := db.CreateTable(ctx, driver.TableConfig{Name: "fail-table", PartitionKey: "pk"})
	require.Error(t, err)
	assert.Equal(t, injectedErr, err)
}

func TestWithErrorInjectionRecorded(t *testing.T) {
	rec := recorder.New(config.RealClock{})
	inj := inject.NewInjector()
	db, _ := newTestDatabase(WithErrorInjection(inj), WithRecorder(rec))
	ctx := context.Background()

	injectedErr := fmt.Errorf("boom")
	inj.Set(inject.Rule{Service: "database", Operation: "PutItem"}, injectedErr, inject.Always{})

	err := db.CreateTable(ctx, driver.TableConfig{Name: "inj-table", PartitionKey: "pk"})
	require.NoError(t, err)

	err = db.PutItem(ctx, "inj-table", map[string]any{"pk": "k1"})
	require.Error(t, err)

	putCalls := rec.CallsFor("database", "PutItem")
	assert.Equal(t, 1, len(putCalls))
	assert.NotNil(t, putCalls[0].Error, "expected recorded PutItem call to have an error")
}

func TestWithErrorInjectionRemoved(t *testing.T) {
	inj := inject.NewInjector()
	db, _ := newTestDatabase(WithErrorInjection(inj))
	ctx := context.Background()

	injectedErr := fmt.Errorf("fail")
	inj.Set(inject.Rule{Service: "database", Operation: "CreateTable"}, injectedErr, inject.Always{})

	err := db.CreateTable(ctx, driver.TableConfig{Name: "test", PartitionKey: "pk"})
	require.Error(t, err)

	inj.Remove(inject.Rule{Service: "database", Operation: "CreateTable"})

	err = db.CreateTable(ctx, driver.TableConfig{Name: "test", PartitionKey: "pk"})
	require.NoError(t, err)
}

func TestWithRateLimiter(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"))
	d := dynamodb.New(opts)
	limiter := ratelimit.New(1, 1, fc)
	db := NewDatabase(d, WithRateLimiter(limiter))
	ctx := context.Background()

	err := db.CreateTable(ctx, driver.TableConfig{Name: "rl-table", PartitionKey: "pk"})
	require.NoError(t, err)

	_, err = db.ListTables(ctx)
	require.Error(t, err, "expected rate limit error on second call without time advance")
}

func TestWithLatency(t *testing.T) {
	latency := 1 * time.Millisecond
	db, _ := newTestDatabase(WithLatency(latency))
	ctx := context.Background()

	err := db.CreateTable(ctx, driver.TableConfig{Name: "lat-table", PartitionKey: "pk"})
	require.NoError(t, err)

	tables, err := db.ListTables(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, len(tables))
}

func TestAllOptionsComposed(t *testing.T) {
	rec := recorder.New(config.RealClock{})
	mc := metrics.NewCollector(config.RealClock{})
	inj := inject.NewInjector()
	latency := 1 * time.Millisecond

	db, _ := newTestDatabase(
		WithRecorder(rec),
		WithMetrics(mc),
		WithErrorInjection(inj),
		WithLatency(latency),
	)
	ctx := context.Background()

	err := db.CreateTable(ctx, driver.TableConfig{Name: "all-opts", PartitionKey: "pk"})
	require.NoError(t, err)

	err = db.PutItem(ctx, "all-opts", map[string]any{"pk": "k1"})
	require.NoError(t, err)

	assert.Equal(t, 2, rec.CallCount())

	q := metrics.NewQuery(mc)
	assert.Equal(t, 2, q.ByName("calls_total").Count())
}

func TestUpdateItemPortable(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	setupTableWithItem(t, db)

	t.Run("success", func(t *testing.T) {
		result, err := db.UpdateItem(ctx, driver.UpdateItemInput{
			Table: "test-table",
			Key:   map[string]any{"pk": "user1", "sk": "item1"},
			Actions: []driver.UpdateAction{
				{Action: "SET", Field: "data", Value: "updated"},
			},
		})
		require.NoError(t, err)
		assert.Equal(t, "updated", result["data"])
	})

	t.Run("table not found", func(t *testing.T) {
		_, err := db.UpdateItem(ctx, driver.UpdateItemInput{
			Table: "no-table",
			Key:   map[string]any{"pk": "k1"},
			Actions: []driver.UpdateAction{
				{Action: "SET", Field: "data", Value: "v"},
			},
		})
		require.Error(t, err)
	})
}

func TestBatchPutItemsPortable(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	err := db.CreateTable(ctx, driver.TableConfig{Name: "batch-table", PartitionKey: "pk", SortKey: "sk"})
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		items := []map[string]any{
			{"pk": "u1", "sk": "a", "val": "one"},
			{"pk": "u2", "sk": "b", "val": "two"},
		}
		batchErr := db.BatchPutItems(ctx, "batch-table", items)
		require.NoError(t, batchErr)

		item, getErr := db.GetItem(ctx, "batch-table", map[string]any{"pk": "u1", "sk": "a"})
		require.NoError(t, getErr)
		assert.Equal(t, "one", item["val"])
	})

	t.Run("table not found", func(t *testing.T) {
		batchErr := db.BatchPutItems(ctx, "no-table", []map[string]any{{"pk": "k1"}})
		require.Error(t, batchErr)
	})
}

func TestBatchGetItemsPortable(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	err := db.CreateTable(ctx, driver.TableConfig{Name: "bget-table", PartitionKey: "pk", SortKey: "sk"})
	require.NoError(t, err)

	err = db.PutItem(ctx, "bget-table", map[string]any{"pk": "u1", "sk": "a", "val": "one"})
	require.NoError(t, err)

	err = db.PutItem(ctx, "bget-table", map[string]any{"pk": "u2", "sk": "b", "val": "two"})
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		keys := []map[string]any{
			{"pk": "u1", "sk": "a"},
			{"pk": "u2", "sk": "b"},
		}
		items, batchErr := db.BatchGetItems(ctx, "bget-table", keys)
		require.NoError(t, batchErr)
		assert.Equal(t, 2, len(items))
	})

	t.Run("table not found", func(t *testing.T) {
		_, batchErr := db.BatchGetItems(ctx, "no-table", []map[string]any{{"pk": "k1"}})
		require.Error(t, batchErr)
	})
}

func TestUpdateTTLPortable(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	err := db.CreateTable(ctx, driver.TableConfig{Name: "ttl-table", PartitionKey: "pk"})
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		ttlErr := db.UpdateTTL(ctx, "ttl-table", driver.TTLConfig{Enabled: true, AttributeName: "expires_at"})
		require.NoError(t, ttlErr)
	})

	t.Run("table not found", func(t *testing.T) {
		ttlErr := db.UpdateTTL(ctx, "no-table", driver.TTLConfig{Enabled: true, AttributeName: "ttl"})
		require.Error(t, ttlErr)
	})
}

func TestDescribeTTLPortable(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	err := db.CreateTable(ctx, driver.TableConfig{Name: "dttl-table", PartitionKey: "pk"})
	require.NoError(t, err)

	err = db.UpdateTTL(ctx, "dttl-table", driver.TTLConfig{Enabled: true, AttributeName: "expires_at"})
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		cfg, descErr := db.DescribeTTL(ctx, "dttl-table")
		require.NoError(t, descErr)
		assert.True(t, cfg.Enabled)
		assert.Equal(t, "expires_at", cfg.AttributeName)
	})

	t.Run("table not found", func(t *testing.T) {
		_, descErr := db.DescribeTTL(ctx, "no-table")
		require.Error(t, descErr)
	})
}

func TestUpdateStreamConfigPortable(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	err := db.CreateTable(ctx, driver.TableConfig{Name: "stream-table", PartitionKey: "pk"})
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		streamErr := db.UpdateStreamConfig(ctx, "stream-table", driver.StreamConfig{
			Enabled:  true,
			ViewType: "NEW_AND_OLD_IMAGES",
		})
		require.NoError(t, streamErr)
	})

	t.Run("table not found", func(t *testing.T) {
		streamErr := db.UpdateStreamConfig(ctx, "no-table", driver.StreamConfig{Enabled: true})
		require.Error(t, streamErr)
	})
}

func TestGetStreamRecordsPortable(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	err := db.CreateTable(ctx, driver.TableConfig{Name: "gsrec-table", PartitionKey: "pk"})
	require.NoError(t, err)

	err = db.UpdateStreamConfig(ctx, "gsrec-table", driver.StreamConfig{
		Enabled:  true,
		ViewType: "NEW_AND_OLD_IMAGES",
	})
	require.NoError(t, err)

	err = db.PutItem(ctx, "gsrec-table", map[string]any{"pk": "k1", "data": "v1"})
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		iter, recErr := db.GetStreamRecords(ctx, "gsrec-table", 10, "")
		require.NoError(t, recErr)
		require.NotNil(t, iter)
		assert.GreaterOrEqual(t, len(iter.Records), 1)
	})

	t.Run("table not found", func(t *testing.T) {
		_, recErr := db.GetStreamRecords(ctx, "no-table", 10, "")
		require.Error(t, recErr)
	})
}

func TestTransactWriteItemsPortable(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	err := db.CreateTable(ctx, driver.TableConfig{Name: "txn-table", PartitionKey: "pk", SortKey: "sk"})
	require.NoError(t, err)

	t.Run("success puts", func(t *testing.T) {
		puts := []map[string]any{
			{"pk": "u1", "sk": "a", "val": "one"},
			{"pk": "u2", "sk": "b", "val": "two"},
		}
		txnErr := db.TransactWriteItems(ctx, "txn-table", puts, nil)
		require.NoError(t, txnErr)

		item, getErr := db.GetItem(ctx, "txn-table", map[string]any{"pk": "u1", "sk": "a"})
		require.NoError(t, getErr)
		assert.Equal(t, "one", item["val"])
	})

	t.Run("success deletes", func(t *testing.T) {
		deletes := []map[string]any{
			{"pk": "u1", "sk": "a"},
		}
		txnErr := db.TransactWriteItems(ctx, "txn-table", nil, deletes)
		require.NoError(t, txnErr)

		item, _ := db.GetItem(ctx, "txn-table", map[string]any{"pk": "u1", "sk": "a"})
		assert.Nil(t, item)
	})

	t.Run("table not found", func(t *testing.T) {
		txnErr := db.TransactWriteItems(ctx, "no-table", []map[string]any{{"pk": "k1"}}, nil)
		require.Error(t, txnErr)
	})
}

func TestPortableDeleteTableError(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	err := db.DeleteTable(ctx, "no-table")
	require.Error(t, err)
}

func TestPortableGetItemError(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	_, err := db.GetItem(ctx, "no-table", map[string]any{"pk": "k1"})
	require.Error(t, err)
}

func TestPortablePutItemError(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	err := db.PutItem(ctx, "no-table", map[string]any{"pk": "k1"})
	require.Error(t, err)
}

func TestCreateIndexPortable(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	err := db.CreateTable(ctx, driver.TableConfig{Name: "idx-table", PartitionKey: "pk", SortKey: "sk"})
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		info, createErr := db.CreateIndex(ctx, "idx-table", driver.GSIConfig{
			Name: "gsi-1", PartitionKey: "email", SortKey: "created",
		})
		require.NoError(t, createErr)
		assert.Equal(t, "gsi-1", info.Name)
		assert.Equal(t, "email", info.PartitionKey)
		assert.Equal(t, "created", info.SortKey)
		assert.Equal(t, "ACTIVE", info.Status)
	})

	t.Run("duplicate", func(t *testing.T) {
		_, createErr := db.CreateIndex(ctx, "idx-table", driver.GSIConfig{
			Name: "gsi-1", PartitionKey: "email", SortKey: "created",
		})
		require.Error(t, createErr)
	})

	t.Run("empty name", func(t *testing.T) {
		_, createErr := db.CreateIndex(ctx, "idx-table", driver.GSIConfig{
			Name: "", PartitionKey: "email",
		})
		require.Error(t, createErr)
	})

	t.Run("table not found", func(t *testing.T) {
		_, createErr := db.CreateIndex(ctx, "no-table", driver.GSIConfig{
			Name: "gsi-1", PartitionKey: "email",
		})
		require.Error(t, createErr)
	})
}

func TestDeleteIndexPortable(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	err := db.CreateTable(ctx, driver.TableConfig{Name: "delidx-table", PartitionKey: "pk"})
	require.NoError(t, err)

	_, err = db.CreateIndex(ctx, "delidx-table", driver.GSIConfig{
		Name: "gsi-del", PartitionKey: "email",
	})
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		delErr := db.DeleteIndex(ctx, "delidx-table", "gsi-del")
		require.NoError(t, delErr)
	})

	t.Run("not found", func(t *testing.T) {
		delErr := db.DeleteIndex(ctx, "delidx-table", "gsi-nonexistent")
		require.Error(t, delErr)
	})

	t.Run("table not found", func(t *testing.T) {
		delErr := db.DeleteIndex(ctx, "no-table", "gsi-del")
		require.Error(t, delErr)
	})
}

func TestDescribeIndexPortable(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	err := db.CreateTable(ctx, driver.TableConfig{Name: "descidx-table", PartitionKey: "pk"})
	require.NoError(t, err)

	_, err = db.CreateIndex(ctx, "descidx-table", driver.GSIConfig{
		Name: "gsi-desc", PartitionKey: "email", SortKey: "ts",
	})
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		info, descErr := db.DescribeIndex(ctx, "descidx-table", "gsi-desc")
		require.NoError(t, descErr)
		assert.Equal(t, "gsi-desc", info.Name)
		assert.Equal(t, "email", info.PartitionKey)
		assert.Equal(t, "ts", info.SortKey)
		assert.Equal(t, "ACTIVE", info.Status)
	})

	t.Run("not found", func(t *testing.T) {
		_, descErr := db.DescribeIndex(ctx, "descidx-table", "no-gsi")
		require.Error(t, descErr)
	})

	t.Run("table not found", func(t *testing.T) {
		_, descErr := db.DescribeIndex(ctx, "no-table", "gsi-desc")
		require.Error(t, descErr)
	})
}

func TestListIndexesPortable(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	err := db.CreateTable(ctx, driver.TableConfig{Name: "listidx-table", PartitionKey: "pk"})
	require.NoError(t, err)

	t.Run("empty", func(t *testing.T) {
		indexes, listErr := db.ListIndexes(ctx, "listidx-table")
		require.NoError(t, listErr)
		assert.Equal(t, 0, len(indexes))
	})

	_, err = db.CreateIndex(ctx, "listidx-table", driver.GSIConfig{
		Name: "gsi-a", PartitionKey: "email",
	})
	require.NoError(t, err)

	_, err = db.CreateIndex(ctx, "listidx-table", driver.GSIConfig{
		Name: "gsi-b", PartitionKey: "name", SortKey: "age",
	})
	require.NoError(t, err)

	t.Run("two indexes", func(t *testing.T) {
		indexes, listErr := db.ListIndexes(ctx, "listidx-table")
		require.NoError(t, listErr)
		assert.Equal(t, 2, len(indexes))
	})

	t.Run("table not found", func(t *testing.T) {
		_, listErr := db.ListIndexes(ctx, "no-table")
		require.Error(t, listErr)
	})
}

func TestTaggingPortable(t *testing.T) {
	db, _ := newTestDatabase()
	ctx := context.Background()

	require.NoError(t, db.CreateTable(ctx, driver.TableConfig{Name: "tag-table", PartitionKey: "pk"}))

	t.Run("tag and list", func(t *testing.T) {
		require.NoError(t, db.TagResource(ctx, "tag-table", map[string]string{"env": "prod", "team": "data"}))

		got, err := db.ListTagsOfResource(ctx, "tag-table")
		require.NoError(t, err)
		assert.Equal(t, "prod", got["env"])
		assert.Equal(t, "data", got["team"])
	})

	t.Run("untag removes keys", func(t *testing.T) {
		require.NoError(t, db.UntagResource(ctx, "tag-table", []string{"env"}))

		got, err := db.ListTagsOfResource(ctx, "tag-table")
		require.NoError(t, err)
		_, hasEnv := got["env"]
		assert.False(t, hasEnv)
		assert.Equal(t, "data", got["team"])
	})

	t.Run("missing table errors", func(t *testing.T) {
		require.Error(t, db.TagResource(ctx, "no-table", map[string]string{"k": "v"}))
		require.Error(t, db.UntagResource(ctx, "no-table", []string{"k"}))
		_, err := db.ListTagsOfResource(ctx, "no-table")
		require.Error(t, err)
	})
}
