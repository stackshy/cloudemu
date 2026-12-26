package drivertest

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// Sizes of the keyed table fixtures.
const (
	costItems   = 20000
	costBatch   = 1000
	costLimit   = 10
	costSlack   = 4 // clock reads of a call that are not for an item
	placeItems  = 10
	placeLimit  = 3
	raceWriters = 4
	raceRounds  = 150
	raceKeys    = 20
	keyedPK     = "u1"
	bySortIndex = "by-sk"
	expiryField = "exp"
)

// readCounter is a clock that counts how often it is read. A database with
// a TTL reads the clock once for each item it visits.
type readCounter struct {
	*config.FakeClock
	reads atomic.Int64
}

// Now counts the read.
func (c *readCounter) Now() time.Time {
	c.reads.Add(1)

	return c.FakeClock.Now()
}

// RunKeyedTable checks that Query and Scan page a table by key: a page reads
// only its own items, an item written or deleted between two pages does not
// shift the second, and the order of a table and its index follows every
// write and survives a restore. newDriver returns an empty database that
// tells the time by the clock it is given.
func RunKeyedTable(t *testing.T, newDriver func(clock config.Clock) dbdriver.Database) {
	t.Helper()

	fresh := func() dbdriver.Database { return newDriver(config.NewFakeClock(time.Unix(0, 0))) }

	t.Run("PageCost", func(t *testing.T) { testPageCost(t, newDriver) })
	t.Run("KeepsPlace", func(t *testing.T) { testKeepsPlace(t, fresh()) })
	t.Run("IndexOrder", func(t *testing.T) { testIndexOrder(t, fresh(), fresh()) })
	t.Run("ConcurrentWrites", func(t *testing.T) { testKeyedConcurrentWrites(t, fresh()) })
}

func sortKeyName(i int) string { return fmt.Sprintf("s%06d", i) }

func partitionQuery(limit int, desc bool) dbdriver.QueryInput {
	return dbdriver.QueryInput{
		Table: confTable, Limit: limit, SortDescending: desc,
		KeyCondition: dbdriver.KeyCondition{PartitionKey: confPK, PartitionVal: keyedPK},
	}
}

// readPage is one Query or Scan page after the given key or token.
type readPage func(startKey map[string]any, token string) (*dbdriver.QueryResult, error)

// tableReads returns the ways to page the items of confTable's partition u1.
func tableReads(d dbdriver.Database, limit int) map[string]readPage {
	ctx := context.Background()

	query := func(desc bool) readPage {
		return func(key map[string]any, token string) (*dbdriver.QueryResult, error) {
			in := partitionQuery(limit, desc)
			in.ExclusiveStartKey, in.PageToken = key, token

			return d.Query(ctx, in)
		}
	}

	return map[string]readPage{
		"Query":     query(false),
		"QueryDesc": query(true),
		"Scan": func(key map[string]any, token string) (*dbdriver.QueryResult, error) {
			return d.Scan(ctx, dbdriver.ScanInput{Table: confTable, Limit: limit, ExclusiveStartKey: key, PageToken: token})
		},
	}
}

// testPageCost reads page 2 of a large partition and counts the items it
// visits: those of the page and the one that tells it a page follows.
func testPageCost(t *testing.T, newDriver func(clock config.Clock) dbdriver.Database) {
	t.Helper()

	ctx := context.Background()
	clock := &readCounter{FakeClock: config.NewFakeClock(time.Unix(0, 0))}
	d := newDriver(clock)

	mustCreateTable(t, d, confTable)
	requireNoError(t, d.UpdateTTL(ctx, confTable, dbdriver.TTLConfig{Enabled: true, AttributeName: expiryField}), "UpdateTTL")

	for lo := 0; lo < costItems; lo += costBatch {
		items := make([]map[string]any, 0, costBatch)
		for i := range costBatch {
			items = append(items, map[string]any{confPK: keyedPK, confSK: sortKeyName(lo + i), expiryField: int64(time.Hour)})
		}

		requireNoError(t, d.BatchPutItems(ctx, confTable, items), "BatchPutItems")
	}

	for name, read := range tableReads(d, costLimit) {
		first, err := read(nil, "")
		requireNoError(t, err, name)

		if first.LastEvaluatedKey == nil || first.NextPageToken == "" {
			t.Fatalf("%s: page 1 of a large table has no continuation", name)
		}

		second := func(by string, key map[string]any, token string) {
			before := clock.reads.Load()

			page, err := read(key, token)
			requireNoError(t, err, name)

			visited := clock.reads.Load() - before
			if len(page.Items) != costLimit || visited > costLimit+1+costSlack {
				t.Errorf("%s by %s: page 2 has %d items and visited %d, want %d and at most %d",
					name, by, len(page.Items), visited, costLimit, costLimit+1)
			}
		}

		second("ExclusiveStartKey", first.LastEvaluatedKey, "")
		second("PageToken", nil, first.NextPageToken)
	}
}

// testKeepsPlace deletes the last item of a page and adds one before it: the
// next page goes on right after the deleted item.
func testKeepsPlace(t *testing.T, d dbdriver.Database) {
	t.Helper()

	ctx := context.Background()

	mustCreateTable(t, d, confTable)

	put := func(i int) {
		requireNoError(t, d.PutItem(ctx, confTable, map[string]any{confPK: keyedPK, confSK: sortKeyName(i)}), "PutItem")
	}

	for name, read := range tableReads(d, placeLimit) {
		for _, byKey := range []bool{true, false} {
			for i := range placeItems {
				put(i * placeItems)
			}

			first, err := read(nil, "")
			requireNoError(t, err, name)

			last := first.Items[len(first.Items)-1]
			full := walkItems(t, read)

			requireNoError(t, d.DeleteItem(ctx, confTable, keyOf(keyedPK, fmt.Sprint(last[confSK]))), "DeleteItem")
			put(1)
			put(placeItems*placeItems - 1)

			key, token := first.LastEvaluatedKey, ""
			if !byKey {
				key, token = nil, first.NextPageToken
			}

			next, err := read(key, token)
			requireNoError(t, err, name)

			if got, want := sortKeysOf(next.Items), full[placeLimit:2*placeLimit]; !slices.Equal(got, want) {
				t.Errorf("%s (by key %v): page 2 after the change is %v, want %v", name, byKey, got, want)
			}

			requireNoError(t, d.DeleteItem(ctx, confTable, keyOf(keyedPK, sortKeyName(1))), "DeleteItem")
			requireNoError(t, d.DeleteItem(ctx, confTable, keyOf(keyedPK, sortKeyName(placeItems*placeItems-1))), "DeleteItem")
		}

		_, err := read(nil, "not-a-token")
		assertInvalidArgument(t, err, name+" (bad token)")
	}

	_, err := tableReads(d, placeLimit)["Query"](keyOf("other", sortKeyName(0)), "")
	assertInvalidArgument(t, err, "Query (start key of another partition)")
}

// testIndexOrder pages an index added after the items, after items moved in
// it, and after restored took the state over.
func testIndexOrder(t *testing.T, d, restored dbdriver.Database) {
	t.Helper()

	ctx := context.Background()

	mustCreateTable(t, d, confTable)

	for _, pk := range []string{"c", "a", "b", "d"} {
		requireNoError(t, d.PutItem(ctx, confTable, map[string]any{confPK: pk, confSK: "x"}), "PutItem")
	}

	_, err := d.CreateIndex(ctx, confTable, dbdriver.GSIConfig{Name: bySortIndex, PartitionKey: confSK, SortKey: confPK})
	requireNoError(t, err, "CreateIndex")

	check := func(stage string, want ...string) {
		t.Helper()

		var got []string

		in := dbdriver.QueryInput{
			Table: confTable, IndexName: bySortIndex, Limit: placeLimit, SortDescending: true,
			KeyCondition: dbdriver.KeyCondition{PartitionKey: confSK, PartitionVal: "x"},
		}

		for range placeItems {
			page, qerr := d.Query(ctx, in)
			requireNoError(t, qerr, "Query(index)")

			for _, it := range page.Items {
				got = append(got, fmt.Sprint(it[confPK]))
			}

			if in.ExclusiveStartKey = page.LastEvaluatedKey; page.LastEvaluatedKey == nil {
				break
			}
		}

		if !slices.Equal(got, want) {
			t.Errorf("%s: the index lists %v, want %v", stage, got, want)
		}
	}

	check("back-filled", "d", "c", "b", "a")

	requireNoError(t, d.TransactWriteItems(ctx, confTable,
		[]map[string]any{{confPK: "e", confSK: "x"}, {confPK: "a", confSK: "y"}}, []map[string]any{keyOf("b", "x")}), "TransactWriteItems")
	check("after writes", "e", "d", "c", "a")

	from, to := d.(snapshot.Snapshottable), restored.(snapshot.Snapshottable) //nolint:forcetypeassert // every provider is one

	snap, err := snapshottest.Take(ctx, from, snapshot.Options{})
	requireNoError(t, err, "Snapshot")
	requireNoError(t, to.Restore(ctx, snap), "Restore")

	d = restored

	check("restored", "e", "d", "c", "a")
	requireNoError(t, d.DeleteItem(ctx, confTable, keyOf("d", "x")), "DeleteItem")
	check("restored, after a delete", "e", "c", "a")
}

// testKeyedConcurrentWrites pages the table while other goroutines put and
// delete its items, then checks that the pages hold exactly the items left.
func testKeyedConcurrentWrites(t *testing.T, d dbdriver.Database) {
	t.Helper()

	ctx := context.Background()

	mustCreateTable(t, d, confTable)

	var wg sync.WaitGroup

	startWriters(&wg, d)

	for name, read := range tableReads(d, placeLimit) {
		wg.Go(func() {
			var key map[string]any

			for range raceRounds {
				page, err := read(key, "")
				if err != nil {
					t.Errorf("%s: %v", name, err)

					return
				}

				key = page.LastEvaluatedKey
			}
		})
	}

	wg.Wait()

	var want []string

	for i := range raceKeys {
		if _, err := d.GetItem(ctx, confTable, keyOf(keyedPK, sortKeyName(i))); err == nil {
			want = append(want, sortKeyName(i))
		}
	}

	for name, read := range tableReads(d, placeLimit) {
		got := walkItems(t, read)
		slices.Sort(got)

		if !slices.Equal(got, want) {
			t.Errorf("%s: lists %v, want %v", name, got, want)
		}
	}
}

// startWriters puts and deletes the same few items from several goroutines.
func startWriters(wg *sync.WaitGroup, d dbdriver.Database) {
	ctx := context.Background()

	for w := range raceWriters {
		wg.Go(func() {
			for i := range raceRounds {
				sk := sortKeyName((i + w) % raceKeys)
				if i%raceWriters == w {
					_ = d.DeleteItem(ctx, confTable, keyOf(keyedPK, sk))

					continue
				}

				_ = d.PutItem(ctx, confTable, map[string]any{confPK: keyedPK, confSK: sk, "round": i})
			}
		})
	}
}

// walkItems pages through read by key and returns the sort keys in order.
func walkItems(t *testing.T, read readPage) []string {
	t.Helper()

	var (
		out []string
		key map[string]any
	)

	for range maxWalkPages {
		page, err := read(key, "")
		requireNoError(t, err, "page")

		out = append(out, sortKeysOf(page.Items)...)

		if key = page.LastEvaluatedKey; key == nil {
			return out
		}
	}

	t.Fatal("paging did not end")

	return nil
}

func sortKeysOf(items []map[string]any) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, fmt.Sprint(it[confSK]))
	}

	return out
}
