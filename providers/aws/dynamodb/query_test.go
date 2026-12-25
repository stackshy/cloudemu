package dynamodb

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

// bigTableItems is the size of the tables the page tests read.
const bigTableItems = 100000

// countingIndex counts the order index entries a page visits.
type countingIndex struct {
	orderIndex
	visited int
}

func (c *countingIndex) RangeFrom(after string, chunk int, fn func(entry, itemKey string) bool) {
	c.orderIndex.RangeFrom(after, chunk, func(e, k string) bool { c.visited++; return fn(e, k) })
}

func (c *countingIndex) RangeBefore(before string, chunk int, fn func(entry, itemKey string) bool) {
	c.orderIndex.RangeBefore(before, chunk, func(e, k string) bool { c.visited++; return fn(e, k) })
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
	m := newTestMock()
	ctx := context.Background()
	createTestTable(m, "big")
	putItems(t, m, "big", bigTableItems, func(i int) map[string]any {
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
			idx := &countingIndex{orderIndex: td.order}

			page, err := m.query(td, idx, &next)
			requireNoError(t, err)

			if desc {
				wantSortKeys(t, page.Items, bigTableItems-1-limit, -1)
			} else {
				wantSortKeys(t, page.Items, limit, 1)
			}

			if len(page.Items) != limit || idx.visited > limit+1 {
				t.Errorf("desc=%v %s: page 2 returned %d items and visited %d entries, want %d and at most %d",
					desc, name, len(page.Items), idx.visited, limit, limit+1)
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
// which rebuilds the order index. Items that tie on the index keys list in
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

// entriesOf counts the order index entries of one view.
func entriesOf(td *tableData, view string) int {
	n := 0

	td.order.RangeFrom("", 0, func(entry, _ string) bool {
		if len(entry) > len(view) && entry[:len(view)+1] == view+indexSep {
			n++
		}

		return true
	})

	return n
}

// TestQueryConcurrentWrites pages Query and Scan while other goroutines put,
// move and delete items, then checks that the order index holds exactly one
// current entry per item and view.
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
	want := 0

	for key, item := range td.items.All() {
		for _, d := range tableIndexes(&td.config) {
			if e, ok := d.entry(item); ok {
				want++

				if got, _ := td.order.Get(e); got != key {
					t.Fatalf("item %s has no entry %q in view %q", key, e, d.name)
				}
			}
		}
	}

	if got := td.order.Len(); got != want {
		t.Fatalf("the order index holds %d entries for %d item views", got, want)
	}
}

func orderKey(v any) string { return string(appendOrderKey(nil, v)) }

// TestOrderKey checks that each list, in DynamoDB's documented order, has
// strictly ascending order keys, and that equal numbers spelled differently
// share one key.
func TestOrderKey(t *testing.T) {
	ordered := [][]any{
		{
			expr.Number("-1e10"), expr.Number("-123.5"), expr.Number("-123.45"), expr.Number("-123"), expr.Number("-1"),
			expr.Number("-0.5"), expr.Number("-0.05"), expr.Number("0"), expr.Number("1e-130"), expr.Number("0.05"),
			expr.Number("0.5"), expr.Number("1"), expr.Number("1.5"), expr.Number("9"), expr.Number("10"),
			expr.Number("123"), expr.Number("123.45"), expr.Number("123.5"), expr.Number("99999999999999999999999999999999999998"),
			expr.Number("99999999999999999999999999999999999999"), expr.Number("1e125"),
		},
		{"", "\x00", "\x00\x00", "\x00a", "A", "Z", "a", "a\x00", "aa", "ab", "b", "é", "日本"},
		{[]byte{}, []byte{0}, []byte{0, 0}, []byte{0, 1}, []byte{1}, []byte{0x7f}, []byte{0x80}, []byte{0xff}, []byte{0xff, 0}},
		{expr.Number("5"), "5", nil, []byte("5")},
	}

	for _, list := range ordered {
		for i := 1; i < len(list); i++ {
			if a, b := orderKey(list[i-1]), orderKey(list[i]); a >= b {
				t.Errorf("order key of %#v (%x) is not below that of %#v (%x)", list[i-1], a, list[i], b)
			}
		}
	}

	same := [][]any{
		{expr.Number("100"), expr.Number("100.0"), expr.Number("1e2"), expr.Number("+1E+2"), expr.Number("0100"), 100, int64(100), 100.0},
		{expr.Number("0"), expr.Number("-0"), expr.Number("0.000"), expr.Number("0e5"), 0},
		{expr.Number("-0.25"), expr.Number("-2.5e-1"), -0.25},
	}

	for _, group := range same {
		for _, v := range group[1:] {
			if orderKey(v) != orderKey(group[0]) {
				t.Errorf("%#v and %#v are equal but have different order keys", group[0], v)
			}
		}
	}

	if got := orderKeyOf(map[string]any{"pk": "a"}, "pk", ""); got != orderKey("a")+string(tagMissing) {
		t.Errorf("a key the table does not define must encode as missing, got %x", got)
	}
}

// FuzzOrderKey checks the order key against DynamoDB's order: numbers by
// exact value, strings and binaries by unsigned bytes, and a partition key
// followed by a sort key by the first, then the second.
func FuzzOrderKey(f *testing.F) {
	f.Add("1.5", "-2e3", "ab", "a\x00b", []byte{0, 1}, []byte{0xff})
	f.Add("0.000", "-0", "", "\x00", []byte{}, []byte{0})
	f.Add("123456789012345678901234567890123456", "123456789012345678901234567890123457", "z", "y", []byte("a"), []byte("ab"))

	f.Fuzz(func(t *testing.T, n1, n2, s1, s2 string, b1, b2 []byte) {
		r1, ok1 := new(big.Rat).SetString(n1)
		r2, ok2 := new(big.Rat).SetString(n2)

		if ok1 && ok2 && smallDecimal(n1) && smallDecimal(n2) {
			checkOrder(t, expr.Number(n1), expr.Number(n2), r1.Cmp(r2))
			checkPair(t, expr.Number(n1), s1, expr.Number(n2), s2, cmp.Or(r1.Cmp(r2), strings.Compare(s1, s2)))
		}

		checkOrder(t, s1, s2, strings.Compare(s1, s2))
		checkOrder(t, b1, b2, bytes.Compare(b1, b2))
		checkPair(t, s1, b1, s2, b2, cmp.Or(strings.Compare(s1, s2), bytes.Compare(b1, b2)))
	})
}

// smallDecimal reports whether s is decimal text the way DynamoDB writes a
// number: digits, a point, a sign and an exponent, with a small exponent.
func smallDecimal(s string) bool {
	if s == "" || strings.Trim(s, "0123456789.+-eE") != "" {
		return false
	}

	_, power, ok := strings.Cut(strings.ToLower(s), "e")

	return !ok || len(power) <= 4
}

func checkOrder(t *testing.T, a, b any, want int) {
	t.Helper()

	if got := strings.Compare(orderKey(a), orderKey(b)); got != want {
		t.Fatalf("order keys of %#v and %#v compare %d, want %d", a, b, got, want)
	}
}

func checkPair(t *testing.T, pk1, sk1, pk2, sk2 any, want int) {
	t.Helper()

	k1 := orderKeyOf(map[string]any{"pk": pk1, "sk": sk1}, "pk", "sk")
	k2 := orderKeyOf(map[string]any{"pk": pk2, "sk": sk2}, "pk", "sk")

	if got := strings.Compare(k1, k2); got != want {
		t.Fatalf("keys (%#v, %#v) and (%#v, %#v) compare %d, want %d", pk1, sk1, pk2, sk2, got, want)
	}
}
