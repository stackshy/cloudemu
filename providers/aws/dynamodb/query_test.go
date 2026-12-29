package dynamodb

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/itemindex"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

// bigTableItems is the size of the tables the page tests read.
const bigTableItems = 100000

// countingClock counts its reads. A table with a TTL reads the clock once
// for each item a page visits.
type countingClock struct {
	*config.FakeClock
	reads atomic.Int64
}

func (c *countingClock) Now() time.Time {
	c.reads.Add(1)

	return c.FakeClock.Now()
}

// bigTable returns a mock with a table of bigTableItems items, all with a
// TTL far away, and its clock.
func bigTable(t *testing.T, item func(i int) map[string]any) (*Mock, *countingClock) {
	t.Helper()

	clock := &countingClock{FakeClock: config.NewFakeClock(time.Unix(0, 0))}
	m := New(config.NewOptions(config.WithClock(clock)))
	createTestTable(m, "big")
	requireNoError(t, m.UpdateTTL(context.Background(), "big", driver.TTLConfig{Enabled: true, AttributeName: "exp"}))
	putItems(t, m, "big", bigTableItems, func(i int) map[string]any {
		it := item(i)
		it["exp"] = expr.Number("1e9")

		return it
	})

	return m, clock
}

// putItems writes n items made by item, in batches.
func putItems(t *testing.T, m *Mock, table string, n int, item func(i int) map[string]any) {
	t.Helper()

	const batch = 1000

	for lo := 0; lo < n; lo += batch {
		items := make([]map[string]any, 0, batch)
		for i := lo; i < min(lo+batch, n); i++ {
			items = append(items, item(i))
		}

		requireNoError(t, m.BatchPutItems(context.Background(), table, items))
	}
}

// sortKeys returns the sk attribute of each item, formatted.
func sortKeys(items []map[string]any) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, fmt.Sprint(it["sk"]))
	}

	return out
}

func wantSortKeys(t *testing.T, items []map[string]any, from, step int) {
	t.Helper()

	got := sortKeys(items)
	for i, k := range got {
		if want := fmt.Sprint(from + i*step); k != want {
			t.Fatalf("sort keys %v: item %d is %s, want %s", got, i, k, want)
		}
	}
}

// TestQueryPage reads page 2 of a 100,000-item partition: the page seeks to
// the start key and visits the page's items plus the one that tells it a
// page follows, forward, backward and through a page token.
func TestQueryPage(t *testing.T) {
	ctx := context.Background()
	m, clock := bigTable(t, func(i int) map[string]any {
		return map[string]any{"pk": "p", "sk": expr.Number(fmt.Sprint(i))}
	})

	const limit = 10

	td := m.tables["big"]

	for _, desc := range []bool{false, true} {
		in := driver.QueryInput{
			Table: "big", Limit: limit, SortDescending: desc,
			KeyCondition: driver.KeyCondition{PartitionKey: "pk", PartitionVal: "p"},
		}

		first, err := m.Query(ctx, in)
		requireNoError(t, err)

		if first.LastEvaluatedKey == nil || first.NextPageToken == "" {
			t.Fatalf("desc=%v: page 1 of a large partition has no continuation", desc)
		}

		for name, next := range map[string]driver.QueryInput{
			"ExclusiveStartKey": withStartKey(in, first.LastEvaluatedKey),
			"PageToken":         withToken(in, first.NextPageToken),
		} {
			before := clock.reads.Load()

			page, err := m.query(td, &next)
			requireNoError(t, err)

			visited := clock.reads.Load() - before

			if desc {
				wantSortKeys(t, page.Items, bigTableItems-1-limit, -1)
			} else {
				wantSortKeys(t, page.Items, limit, 1)
			}

			if len(page.Items) != limit || visited > limit+1 {
				t.Errorf("desc=%v %s: page 2 returned %d items and visited %d entries, want %d and at most %d",
					desc, name, len(page.Items), visited, limit, limit+1)
			}
		}
	}
}

func withStartKey(in driver.QueryInput, key map[string]any) driver.QueryInput {
	in.ExclusiveStartKey = key

	return in
}

func withToken(in driver.QueryInput, token string) driver.QueryInput {
	in.PageToken = token

	return in
}

// TestQueryPageKeepsPlace deletes the last item of a page and adds one before
// it: the next page starts right after the deleted item, as DynamoDB seeks to
// a start key that need not exist.
func TestQueryPageKeepsPlace(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	createTestTable(m, "t")
	putItems(t, m, "t", 10, func(i int) map[string]any {
		return map[string]any{"pk": "p", "sk": expr.Number(fmt.Sprint(i * 10))}
	})

	in := driver.QueryInput{Table: "t", Limit: 3, KeyCondition: driver.KeyCondition{PartitionKey: "pk", PartitionVal: "p"}}

	first, err := m.Query(ctx, in)
	requireNoError(t, err)
	wantSortKeys(t, first.Items, 0, 10)

	requireNoError(t, m.DeleteItem(ctx, "t", map[string]any{"pk": "p", "sk": expr.Number("20")}))
	requireNoError(t, m.PutItem(ctx, "t", map[string]any{"pk": "p", "sk": expr.Number("5")}))

	next, err := m.Query(ctx, withStartKey(in, first.LastEvaluatedKey))
	requireNoError(t, err)
	wantSortKeys(t, next.Items, 30, 10)

	_, err = m.Query(ctx, withStartKey(in, map[string]any{"pk": "other", "sk": expr.Number("1")}))
	assertError(t, err, true)

	_, err = m.Query(ctx, withToken(in, "not-a-token"))
	assertError(t, err, true)
}

// TestQueryIndexOrder pages a global index added after the items (so it is
// back-filled), a local index, and both again after a snapshot restore,
// which rebuilds the views. Items that tie on the index keys list in
// table key order.
func TestQueryIndexOrder(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	requireNoError(t, m.CreateTable(ctx, driver.TableConfig{
		Name: "t", PartitionKey: "pk", SortKey: "sk",
		LSIs: []driver.LSIConfig{{Name: "by-rank", SortKey: "rank", Projection: projectionAll}},
	}))
	putItems(t, m, "t", 6, func(i int) map[string]any {
		return map[string]any{"pk": "p", "sk": expr.Number(fmt.Sprint(i)), "grp": "g", "rank": expr.Number(fmt.Sprint(10 - i))}
	})

	_, err := m.CreateIndex(ctx, "t", driver.GSIConfig{Name: "by-grp", PartitionKey: "grp", SortKey: "rank", Projection: projectionAll})
	requireNoError(t, err)

	check := func(stage string) {
		t.Helper()

		gsi := queryAll(t, m, driver.QueryInput{
			Table: "t", IndexName: "by-grp", Limit: 4, KeyCondition: driver.KeyCondition{PartitionKey: "grp", PartitionVal: "g"},
		})
		lsi := queryAll(t, m, driver.QueryInput{
			Table: "t", IndexName: "by-rank", Limit: 4, SortDescending: true,
			KeyCondition: driver.KeyCondition{PartitionKey: "pk", PartitionVal: "p"},
		})

		if g, l := fmt.Sprint(sortKeys(gsi)), fmt.Sprint(sortKeys(lsi)); g != "[5 4 3 2 1 0]" || l != "[0 1 2 3 4 5]" {
			t.Fatalf("%s: GSI order %s, LSI order %s", stage, g, l)
		}
	}

	check("back-filled")

	snap, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := newTestMock()
	requireNoError(t, restored.Restore(ctx, snap))

	m = restored

	check("restored")

	requireNoError(t, m.DeleteIndex(ctx, "t", "by-grp"))

	if n := entriesOf(m.tables["t"], "by-grp"); n != 0 {
		t.Fatalf("a deleted index keeps %d entries", n)
	}
}

// queryAll follows LastEvaluatedKey to the end of the query.
func queryAll(t *testing.T, m *Mock, in driver.QueryInput) []map[string]any {
	t.Helper()

	var out []map[string]any

	for range 100 {
		page, err := m.Query(context.Background(), in)
		requireNoError(t, err)

		out = append(out, page.Items...)
		if page.LastEvaluatedKey == nil {
			return out
		}

		in.ExclusiveStartKey = page.LastEvaluatedKey
	}

	t.Fatal("the query did not end")

	return nil
}

// entriesOf counts the entries of one view.
func entriesOf(td *tableData, view string) int {
	n := 0

	td.items.RangeViewFrom(view, "", 0, func(string, item) bool {
		n++

		return true
	})

	return n
}

// TestQueryConcurrentWrites pages Query and Scan while other goroutines put,
// move and delete items, then checks that every view holds exactly one
// current entry per item.
func TestQueryConcurrentWrites(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	requireNoError(t, m.CreateTable(ctx, driver.TableConfig{
		Name: "t", PartitionKey: "pk", SortKey: "sk",
		GSIs: []driver.GSIConfig{{Name: "by-grp", PartitionKey: "grp", SortKey: "rank", Projection: projectionAll}},
	}))

	const (
		writers = 4
		rounds  = 200
	)

	var wg sync.WaitGroup

	for w := range writers {
		wg.Go(func() {
			for i := range rounds {
				item := map[string]any{"pk": "p", "sk": expr.Number(fmt.Sprint(i % 20)), "grp": fmt.Sprint(w % 2), "rank": expr.Number(fmt.Sprint(i))}
				if i%3 == 0 {
					_ = m.DeleteItem(ctx, "t", map[string]any{"pk": "p", "sk": item["sk"]})

					continue
				}

				_ = m.PutItem(ctx, "t", item)
			}
		})
	}

	reads := []driver.QueryInput{
		{Table: "t", Limit: 3, KeyCondition: driver.KeyCondition{PartitionKey: "pk", PartitionVal: "p"}},
		{
			Table: "t", IndexName: "by-grp", Limit: 3, SortDescending: true,
			KeyCondition: driver.KeyCondition{PartitionKey: "grp", PartitionVal: "1"},
		},
	}

	for _, in := range reads {
		wg.Go(func() {
			for range rounds {
				page, err := m.Query(ctx, in)
				if err != nil {
					t.Errorf("Query: %v", err)

					return
				}

				// Go on from the page's end, or start over at the end.
				in.ExclusiveStartKey = page.LastEvaluatedKey

				if _, err := m.Scan(ctx, driver.ScanInput{Table: "t", Limit: 4}); err != nil {
					t.Errorf("Scan: %v", err)

					return
				}
			}
		})
	}

	wg.Wait()

	td := m.tables["t"]

	for _, v := range itemindex.Views(&td.config) {
		want := map[string]bool{}

		for key, item := range td.items.All() {
			if _, ok := item[v.Fields[0]]; ok {
				want[key] = true
			}
		}

		td.items.RangeViewFrom(v.Name, "", 0, func(entry string, it item) bool {
			key := td.keyOf(it)
			if !want[key] || !strings.HasPrefix(entry, itemindex.Key(it[v.Fields[0]], it[v.Fields[1]])) {
				t.Errorf("view %q: entry %q of item %s is stale or repeated", v.Name, entry, key)
			}

			delete(want, key)

			return true
		})

		if len(want) != 0 {
			t.Errorf("view %q lacks the items %v", v.Name, want)
		}
	}
}
