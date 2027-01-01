package dynamodb

import (
	"context"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

func requireRefusal(t *testing.T, err error, want string) {
	t.Helper()

	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want one with %q", err, want)
	}
}

func testKey(pk string) map[string]any { return map[string]any{"pk": pk, "sk": "1"} }

func testItem(pk string) map[string]any { return map[string]any{"pk": pk, "sk": "1", "v": pk} }

// TestBatchWriteTablesChecksFirst proves a bad entry of one table leaves every
// table unwritten.
func TestBatchWriteTablesChecksFirst(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	createTestTable(m, "a")
	createTestTable(m, "b")

	for want, writes := range map[string]map[string][]driver.BatchWrite{
		"duplicates":     {"a": {{Put: testItem("1")}}, "b": {{Put: testItem("1")}, {Delete: testKey("1")}}},
		"not found":      {"a": {{Put: testItem("1")}}, "gone": {{Put: testItem("1")}}},
		"or equal to 25": {"a": make([]driver.BatchWrite, 20), "b": make([]driver.BatchWrite, 6)},
	} {
		requireRefusal(t, m.BatchWriteTables(ctx, writes), want)
	}

	if _, err := m.GetItem(ctx, "a", testKey("1")); err == nil {
		t.Fatal("a refused batch wrote an item")
	}

	requireNoError(t, m.BatchWriteTables(ctx, map[string][]driver.BatchWrite{"a": {{Put: testItem("1")}}, "b": {{Put: testItem("2")}}}))

	got, err := m.BatchGetTables(ctx, map[string]driver.BatchGet{
		"a": {Keys: []map[string]any{testKey("1"), testKey("9")}, Projection: driver.ItemProjection{Expression: "#v", Names: map[string]string{"#v": "v"}}},
		"b": {Keys: []map[string]any{testKey("2")}},
	})
	requireNoError(t, err)
	assertEqual(t, 1, len(got["a"]))
	assertEqual(t, 1, len(got["a"][0]))
	assertEqual(t, 3, len(got["b"][0]))
}

func TestBatchGetTablesRefusals(t *testing.T) {
	m := newTestMock()
	createTestTable(m, "a")

	for want, get := range map[string]driver.BatchGet{
		"Too many items": {Keys: make([]map[string]any, 101)},
		"#x":             {Projection: driver.ItemProjection{Expression: "#x"}},
	} {
		_, err := m.BatchGetTables(context.Background(), map[string]driver.BatchGet{"a": get})
		requireRefusal(t, err, want)
	}
}

func TestTransactGet(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	createTestTable(m, "a")
	requireNoError(t, m.PutItem(ctx, "a", testItem("1")))

	got, err := m.TransactGet(ctx, []*driver.TransactGet{nil, {Table: "a", Key: testKey("1")}, {Table: "a", Key: testKey("9")}})
	requireNoError(t, err)

	if len(got) != 3 || got[0] != nil || got[1]["v"] != "1" || got[2] != nil {
		t.Fatalf("TransactGet = %v, want only the second item", got)
	}

	_, err = m.TransactGet(ctx, []*driver.TransactGet{{Table: "gone"}})
	requireRefusal(t, err, "not found")

	_, err = m.TransactGet(ctx, make([]*driver.TransactGet, 101))
	requireRefusal(t, err, "or equal to 100")
}

func TestFindShardPosition(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	createTestTable(m, "a")
	requireNoError(t, m.UpdateStreamConfig(ctx, "a", driver.StreamConfig{Enabled: true, ViewType: "KEYS_ONLY"}))
	requireNoError(t, m.PutItem(ctx, "a", testItem("1")))
	requireNoError(t, m.PutItem(ctx, "a", testItem("2")))

	cfg, err := m.DescribeTable(ctx, "a")
	requireNoError(t, err)

	req := driver.ShardIteratorRequest{StreamARN: cfg.StreamArn, ShardID: driver.StreamShardID, SequenceNumber: "2"}

	for kind, left := range map[string]int{
		driver.IteratorTrimHorizon: 2, driver.IteratorLatest: 0, driver.IteratorAtSequenceNumber: 1, driver.IteratorAfterSequenceNumber: 0,
	} {
		req.Type = kind
		at, err := m.FindShardPosition(ctx, &req)
		requireNoError(t, err)

		it, err := m.GetStreamRecords(ctx, at.Table, 0, at.After)
		requireNoError(t, err)

		if len(it.Records) != left {
			t.Errorf("%s leaves %d records, want %d", kind, len(it.Records), left)
		}
	}

	req.Type = "NEWEST"
	_, err = m.FindShardPosition(ctx, &req)
	requireRefusal(t, err, `invalid ShardIteratorType "NEWEST"`)

	req.ShardID = "x"
	_, err = m.FindShardPosition(ctx, &req)
	requireRefusal(t, err, "shard x not found on stream")
}
