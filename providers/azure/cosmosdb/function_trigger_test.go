package cosmosdb

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeCosmosSink records every DeliverCosmosFunctionTrigger call it observes,
// standing in for the Azure Functions provider in tests that only exercise
// the Cosmos DB mock's dispatch, not real function matching/invocation.
type fakeCosmosSink struct {
	mu    sync.Mutex
	calls []cosmosSinkCall
}

type cosmosSinkCall struct {
	database  string
	container string
	body      string
}

func (f *fakeCosmosSink) DeliverCosmosFunctionTrigger(_ context.Context, database, container string, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls = append(f.calls, cosmosSinkCall{database: database, container: container, body: string(body)})
}

func (f *fakeCosmosSink) snapshot() []cosmosSinkCall {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]cosmosSinkCall(nil), f.calls...)
}

// assertTriggerDocument checks that the trigger got one document, want, with
// the system properties the write gave it.
func assertTriggerDocument(t *testing.T, want map[string]any, body string) {
	t.Helper()

	var docs []map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &docs))
	require.Len(t, docs, 1)

	for _, prop := range []string{etagAttr, timestampAttr} {
		assert.NotEmpty(t, docs[0][prop], prop)
		delete(docs[0], prop)
	}

	assert.Equal(t, want, docs[0])
}

func TestPutItemDispatchesCosmosFunctionTrigger(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	sink := &fakeCosmosSink{}
	m.SetFunctionTriggerSink(sink)

	require.NoError(t, m.CreateTable(ctx, driver.TableConfig{Name: "acct/orders-db/orders", PartitionKey: "id"}))

	require.NoError(t, m.PutItem(ctx, "acct/orders-db/orders", map[string]any{"id": "1", "status": "new"}))

	calls := sink.snapshot()
	require.Len(t, calls, 1)
	assert.Equal(t, "orders-db", calls[0].database)
	assert.Equal(t, "orders", calls[0].container)
	assertTriggerDocument(t, map[string]any{"id": "1", "status": "new"}, calls[0].body)
}

func TestUpdateItemDispatchesCosmosFunctionTrigger(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	sink := &fakeCosmosSink{}
	m.SetFunctionTriggerSink(sink)

	require.NoError(t, m.CreateTable(ctx, driver.TableConfig{Name: "acct/orders-db/orders", PartitionKey: "id"}))
	require.NoError(t, m.PutItem(ctx, "acct/orders-db/orders", map[string]any{"id": "1", "status": "new"}))

	_, err := m.UpdateItem(ctx, driver.UpdateItemInput{
		Table: "acct/orders-db/orders",
		Key:   map[string]any{"id": "1"},
		Actions: []driver.UpdateAction{
			{Action: "SET", Field: "status", Value: "shipped"},
		},
	})
	require.NoError(t, err)

	calls := sink.snapshot()
	require.Len(t, calls, 2, "PutItem then UpdateItem should each dispatch once")
	assert.Equal(t, "orders-db", calls[1].database)
	assert.Equal(t, "orders", calls[1].container)
	assertTriggerDocument(t, map[string]any{"id": "1", "status": "shipped"}, calls[1].body)
}

func TestBatchPutItemsDispatchesCosmosFunctionTrigger(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	sink := &fakeCosmosSink{}
	m.SetFunctionTriggerSink(sink)

	require.NoError(t, m.CreateTable(ctx, driver.TableConfig{Name: "acct/orders-db/orders", PartitionKey: "id"}))

	items := []map[string]any{
		{"id": "1", "status": "new"},
		{"id": "2", "status": "new"},
		{"id": "3", "status": "new"},
	}
	require.NoError(t, m.BatchPutItems(ctx, "acct/orders-db/orders", items))

	calls := sink.snapshot()
	require.Len(t, calls, len(items), "BatchPutItems should dispatch once per item")

	gotIDs := make([]string, len(calls))

	for i, call := range calls {
		assert.Equal(t, "orders-db", call.database)
		assert.Equal(t, "orders", call.container)

		var docs []map[string]any
		require.NoError(t, json.Unmarshal([]byte(call.body), &docs))
		require.Len(t, docs, 1, "each dispatch should carry a single-element array")
		gotIDs[i], _ = docs[0]["id"].(string)
	}

	assert.ElementsMatch(t, []string{"1", "2", "3"}, gotIDs)
}

func TestDeleteItemDoesNotDispatchCosmosFunctionTrigger(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	sink := &fakeCosmosSink{}
	m.SetFunctionTriggerSink(sink)

	require.NoError(t, m.CreateTable(ctx, driver.TableConfig{Name: "acct/orders-db/orders", PartitionKey: "id"}))
	require.NoError(t, m.PutItem(ctx, "acct/orders-db/orders", map[string]any{"id": "1"}))
	require.NoError(t, m.DeleteItem(ctx, "acct/orders-db/orders", map[string]any{"id": "1"}))

	calls := sink.snapshot()
	require.Len(t, calls, 1, "only the PutItem should have dispatched; delete must not fire a cosmosDBTrigger")
}

func TestPutItemNoDispatchWithoutSink(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateTable(ctx, driver.TableConfig{Name: "acct/orders-db/orders", PartitionKey: "id"}))

	// A nil sink (the default) must not panic and must simply skip delivery.
	require.NoError(t, m.PutItem(ctx, "acct/orders-db/orders", map[string]any{"id": "1"}))
}

func TestPutItemNoDispatchForUnqualifiedTable(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	sink := &fakeCosmosSink{}
	m.SetFunctionTriggerSink(sink)

	// A table created directly through the flat driver.Database API (no
	// account/database/container encoding) carries no database identity.
	require.NoError(t, m.CreateTable(ctx, driver.TableConfig{Name: "flat-table", PartitionKey: "id"}))
	require.NoError(t, m.PutItem(ctx, "flat-table", map[string]any{"id": "1"}))

	assert.Empty(t, sink.snapshot())
}

func TestCosmosDatabaseContainer(t *testing.T) {
	tests := []struct {
		name          string
		table         string
		wantDatabase  string
		wantContainer string
		wantOK        bool
	}{
		{name: "account qualified", table: "acct/db1/coll1", wantDatabase: "db1", wantContainer: "coll1", wantOK: true},
		{name: "default account", table: "db1/coll1", wantDatabase: "db1", wantContainer: "coll1", wantOK: true},
		{name: "no separator", table: "flat", wantOK: false},
		{name: "empty", table: "", wantOK: false},
		{name: "trailing slash", table: "db1/", wantOK: false},
		{name: "leading slash", table: "/coll1", wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, container, ok := cosmosDatabaseContainer(tt.table)
			assert.Equal(t, tt.wantOK, ok)

			if tt.wantOK {
				assert.Equal(t, tt.wantDatabase, db)
				assert.Equal(t, tt.wantContainer, container)
			}
		})
	}
}
