package tablestorage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	driver "github.com/stackshy/cloudemu/v2/services/tablestorage/driver"
)

func newMock(t *testing.T) *Mock {
	t.Helper()

	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))

	return New(config.NewOptions(config.WithClock(clk), config.WithAccountID("acct")))
}

func seed(t *testing.T, m *Mock, table, pk, rk string, extra driver.Entity) {
	t.Helper()

	e := driver.Entity{"PartitionKey": pk, "RowKey": rk}
	for k, v := range extra {
		e[k] = v
	}

	if _, err := m.InsertEntity(context.Background(), table, pk, rk, e); err != nil {
		t.Fatalf("InsertEntity %s/%s: %v", pk, rk, err)
	}
}

func queryRowKeys(t *testing.T, m *Mock, table, filter string) []string {
	t.Helper()

	res, err := m.QueryEntities(context.Background(), table, driver.QueryOptions{Filter: filter})
	if err != nil {
		t.Fatalf("QueryEntities %q: %v", filter, err)
	}

	rks := make([]string, 0, len(res.Entities))
	for _, e := range res.Entities {
		rks = append(rks, e["RowKey"].(string))
	}

	return rks
}

func TestFilterGrammar(t *testing.T) {
	m := newMock(t)
	if err := m.CreateTable(context.Background(), "tbl"); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	seed(t, m, "tbl", "p", "a", driver.Entity{"Age": 30.0, "Active": true, "Created": "2020-06-01T00:00:00Z"})
	seed(t, m, "tbl", "p", "b", driver.Entity{"Age": 20.0, "Active": false, "Created": "2019-01-01T00:00:00Z"})
	seed(t, m, "tbl", "p", "c", driver.Entity{"Age": 25.0, "Active": true, "Created": "2021-01-01T00:00:00Z"})

	cases := []struct {
		filter string
		want   []string
	}{
		{"Age gt 25", []string{"a"}},
		{"Age ge 25 and Active eq true", []string{"a", "c"}},
		{"Active eq false", []string{"b"}},
		{"not (Age eq 25)", []string{"a", "b"}},
		{"Age lt 25 or Age gt 25", []string{"a", "b"}},
		{"Created gt datetime'2020-01-01T00:00:00Z'", []string{"a", "c"}},
		{"RowKey ge 'b'", []string{"b", "c"}},
	}

	for _, tc := range cases {
		got := queryRowKeys(t, m, "tbl", tc.filter)
		if !sameSet(got, tc.want) {
			t.Errorf("filter %q = %v, want %v", tc.filter, got, tc.want)
		}
	}
}

func TestFilterMalformedRejected(t *testing.T) {
	m := newMock(t)
	_ = m.CreateTable(context.Background(), "tbl")

	for _, bad := range []string{"Age gt", "Age foo 3", "(Age eq 1", "eq 3"} {
		if _, err := m.QueryEntities(context.Background(), "tbl", driver.QueryOptions{Filter: bad}); err == nil {
			t.Errorf("filter %q accepted, want InvalidArgument", bad)
		} else if !cerrors.IsInvalidArgument(err) {
			t.Errorf("filter %q error = %v, want InvalidArgument", bad, err)
		}
	}
}

func TestConditionalUpdateIfMatch(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)
	_ = m.CreateTable(ctx, "tbl")
	seed(t, m, "tbl", "p", "r", driver.Entity{"V": 1.0})

	ent, err := m.GetEntity(ctx, "tbl", "p", "r")
	if err != nil {
		t.Fatalf("GetEntity: %v", err)
	}

	etag := ent["odata.etag"].(string)

	// Stale/incorrect ETag → Aborted.
	_, err = m.UpdateEntity(ctx, "tbl", "p", "r", driver.Entity{"V": 2.0}, driver.UpdateModeReplace, "W/\"stale\"")
	if cerrors.GetCode(err) != cerrors.Aborted {
		t.Fatalf("stale If-Match error = %v, want Aborted", err)
	}

	// Correct ETag → succeeds and rotates the ETag.
	newETag, err := m.UpdateEntity(ctx, "tbl", "p", "r", driver.Entity{"V": 2.0}, driver.UpdateModeReplace, etag)
	if err != nil {
		t.Fatalf("conditional update with current ETag: %v", err)
	}

	if newETag == etag {
		t.Error("ETag did not change after update")
	}
}

func TestDeleteEntityRequiresIfMatch(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)
	_ = m.CreateTable(ctx, "tbl")
	seed(t, m, "tbl", "p", "r", driver.Entity{"V": 1.0})

	if err := m.DeleteEntity(ctx, "tbl", "p", "r", ""); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("DeleteEntity without If-Match error = %v, want InvalidArgument", err)
	}

	if _, err := m.GetEntity(ctx, "tbl", "p", "r"); err != nil {
		t.Fatalf("entity removed despite missing If-Match: %v", err)
	}

	if err := m.DeleteEntity(ctx, "tbl", "p", "r", driver.MatchAny); err != nil {
		t.Fatalf("DeleteEntity with wildcard If-Match: %v", err)
	}
}

func TestApplyBatchAtomicRollback(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)
	_ = m.CreateTable(ctx, "tbl")
	seed(t, m, "tbl", "p", "dup", nil)

	ops := []driver.BatchOp{
		{Type: driver.BatchInsert, PartitionKey: "p", RowKey: "fresh", Entity: driver.Entity{"PartitionKey": "p", "RowKey": "fresh"}},
		{Type: driver.BatchInsert, PartitionKey: "p", RowKey: "dup", Entity: driver.Entity{"PartitionKey": "p", "RowKey": "dup"}},
	}

	_, err := m.ApplyBatch(ctx, "tbl", ops)
	if err == nil {
		t.Fatal("ApplyBatch with a conflicting insert succeeded, want an error")
	}

	if failed, ok := cerrors.DetailOf[driver.BatchFailure](err); !ok || failed.Index != 1 || !cerrors.IsAlreadyExists(err) {
		t.Fatalf("ApplyBatch error = %v, want AlreadyExists at index 1", err)
	}

	// The first insert must have been rolled back.
	if _, err := m.GetEntity(ctx, "tbl", "p", "fresh"); !cerrors.IsNotFound(err) {
		t.Errorf("entity 'fresh' present after rollback (err=%v), want NotFound", err)
	}
}

func TestApplyBatchDeleteRequiresIfMatch(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)
	_ = m.CreateTable(ctx, "tbl")
	seed(t, m, "tbl", "p", "victim", nil)

	ops := []driver.BatchOp{
		{
			Type: driver.BatchInsert, PartitionKey: "p", RowKey: "fresh",
			Entity: driver.Entity{"PartitionKey": "p", "RowKey": "fresh"},
		},
		{Type: driver.BatchDelete, PartitionKey: "p", RowKey: "victim"},
	}

	_, err := m.ApplyBatch(ctx, "tbl", ops)
	failed, ok := cerrors.DetailOf[driver.BatchFailure](err)
	if !ok || failed.Index != 1 || !cerrors.IsInvalidArgument(err) {
		t.Fatalf("ApplyBatch without delete If-Match = %v, want InvalidArgument at index 1", err)
	}

	if _, err := m.GetEntity(ctx, "tbl", "p", "fresh"); !cerrors.IsNotFound(err) {
		t.Errorf("entity 'fresh' present after rejected batch (err=%v), want NotFound", err)
	}

	if _, err := m.GetEntity(ctx, "tbl", "p", "victim"); err != nil {
		t.Errorf("entity 'victim' removed by rejected batch: %v", err)
	}

	ops[1].IfMatch = driver.MatchAny
	if _, err := m.ApplyBatch(ctx, "tbl", ops); err != nil {
		t.Fatalf("ApplyBatch with wildcard delete If-Match: %v", err)
	}
}

// TestApplyBatchRefusesChangeSet: a change set over two partitions or with an
// entity twice is refused before any op runs, also when the table is missing.
func TestApplyBatchRefusesChangeSet(t *testing.T) {
	m := newMock(t)

	op := func(pk, rk string) driver.BatchOp {
		return driver.BatchOp{Type: driver.BatchInsert, PartitionKey: pk, RowKey: rk, Entity: driver.Entity{"PartitionKey": pk, "RowKey": rk}}
	}

	for reason, ops := range map[string][]driver.BatchOp{
		driver.ReasonBatchPartitions: {op("p", "1"), op("q", "2")},
		driver.ReasonBatchDuplicate:  {op("p", "1"), op("p", "1")},
	} {
		_, err := m.ApplyBatch(context.Background(), "missing", ops)
		if cerrors.ReasonOf(err) != reason || !cerrors.IsInvalidArgument(err) {
			t.Errorf("err = %v, want InvalidArgument with the reason %s", err, reason)
		}
	}
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}

	seen := make(map[string]int, len(a))
	for _, s := range a {
		seen[s]++
	}

	for _, s := range b {
		seen[s]--
	}

	for _, n := range seen {
		if n != 0 {
			return false
		}
	}

	return true
}

// TestInt64TypedStoreFilter confirms an Edm.Int64 arriving as a wire string with
// its @odata.type companion is stored as a native int64 so $filter compares it
// numerically, and that the companion survives a $select projection.
func TestInt64TypedStoreFilter(t *testing.T) {
	m := newMock(t)
	if err := m.CreateTable(context.Background(), "tbl"); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	seed(t, m, "tbl", "p", "big", driver.Entity{"Amount": "500", "Amount@odata.type": edmInt64})
	seed(t, m, "tbl", "p", "small", driver.Entity{"Amount": "50", "Amount@odata.type": edmInt64})

	got := queryRowKeys(t, m, "tbl", "Amount gt 100")
	if !sameSet(got, []string{"big"}) {
		t.Errorf("Amount gt 100 = %v, want [big]", got)
	}

	ent, err := m.GetEntity(context.Background(), "tbl", "p", "big")
	if err != nil {
		t.Fatalf("GetEntity: %v", err)
	}

	if n, ok := ent["Amount"].(int64); !ok || n != 500 {
		t.Errorf("stored Amount = %v (%T), want int64(500)", ent["Amount"], ent["Amount"])
	}

	res, err := m.QueryEntities(context.Background(), "tbl", driver.QueryOptions{
		Filter: "PartitionKey eq 'p'",
		Select: "PartitionKey,RowKey,Amount",
	})
	if err != nil {
		t.Fatalf("QueryEntities: %v", err)
	}

	for _, e := range res.Entities {
		if e["Amount@odata.type"] != edmInt64 {
			t.Errorf("projection dropped @odata.type companion: %v", e)
		}
	}
}

// TestDoubleWholeValueRetainsType checks provider compatibility for a typed
// float64 inserted through ApplyBatch. JSON decoding and wire formatting are
// covered by the HTTP fidelity tests in server/azure/tablestorage.
func TestDoubleWholeValueRetainsType(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	if err := m.CreateTable(ctx, "tbl"); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	entity := driver.Entity{
		"PartitionKey": "p",
		"RowKey":       "whole",
		"x":            float64(1),
	}

	if _, err := m.ApplyBatch(ctx, "tbl", []driver.BatchOp{{
		Type:         driver.BatchInsert,
		PartitionKey: "p",
		RowKey:       "whole",
		Entity:       entity,
	}}); err != nil {
		t.Fatalf("ApplyBatch: %v", err)
	}

	got, err := m.GetEntity(ctx, "tbl", "p", "whole")
	if err != nil {
		t.Fatalf("GetEntity: %v", err)
	}

	if value, ok := got["x"].(float64); !ok || value != 1 {
		t.Errorf("stored x = %v (%T), want float64(1)", got["x"], got["x"])
	}
}

// TestDoubleAnnotationRetainsType covers the provider side of an
// Edm.Double-annotated whole number arriving before JSON normalization.
func TestDoubleAnnotationRetainsType(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	if err := m.CreateTable(ctx, "tbl"); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	entity := driver.Entity{
		"PartitionKey": "p",
		"RowKey":       "annotated",
		"x":            json.Number("1"),
		"x@odata.type": edmDouble,
	}

	if _, err := m.InsertEntity(ctx, "tbl", "p", "annotated", entity); err != nil {
		t.Fatalf("InsertEntity: %v", err)
	}

	got, err := m.GetEntity(ctx, "tbl", "p", "annotated")
	if err != nil {
		t.Fatalf("GetEntity: %v", err)
	}

	if value, ok := got["x"].(float64); !ok || value != 1 {
		t.Errorf("stored x = %v (%T), want float64(1)", got["x"], got["x"])
	}
}

func TestFilterInt64LiteralPreservesPrecision(t *testing.T) {
	m := newMock(t)
	if err := m.CreateTable(context.Background(), "tbl"); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	seed(t, m, "tbl", "p", "1", driver.Entity{"big": "9007199254740993", "big@odata.type": edmInt64})
	seed(t, m, "tbl", "p", "2", driver.Entity{"big": "9007199254740992", "big@odata.type": edmInt64})

	for _, tc := range []struct {
		filter string
		want   []string
	}{
		{"big eq 9007199254740993L", []string{"1"}},
		{"big gt 9007199254740992L", []string{"1"}},
	} {
		got := queryRowKeys(t, m, "tbl", tc.filter)
		if !sameSet(got, tc.want) {
			t.Errorf("filter %q = %v, want %v", tc.filter, got, tc.want)
		}
	}
}

// partition is a set of keys of one partition.
type partition string

func (p partition) Contains(partitionKey, _ string) bool { return partitionKey == string(p) }

// TestQueryWithin: a key set limits a query before Top counts and before the
// projection takes the keys out.
func TestQueryWithin(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	if err := m.CreateTable(ctx, "tbl"); err != nil {
		t.Fatal(err)
	}

	for _, pk := range []string{"a", "m", "z"} {
		seed(t, m, "tbl", pk, "1", driver.Entity{"V": pk + "1"})
		seed(t, m, "tbl", pk, "2", driver.Entity{"V": pk + "2"})
	}

	opts := driver.QueryOptions{Select: "V", Top: 1, Within: partition("m")}

	for i, want := range []struct{ value, nextPK, nextRK string }{{"m1", "m", "2"}, {"m2", "", ""}} {
		res, err := m.QueryEntities(ctx, "tbl", opts)
		if err != nil {
			t.Fatal(err)
		}

		if len(res.Entities) != 1 || res.Entities[0]["V"] != want.value {
			t.Fatalf("page %d = %v, want %s", i, res.Entities, want.value)
		}

		if res.NextPartitionKey != want.nextPK || res.NextRowKey != want.nextRK {
			t.Errorf("page %d continues at %q, %q; want %q, %q", i, res.NextPartitionKey, res.NextRowKey, want.nextPK, want.nextRK)
		}

		opts.NextPartitionKey, opts.NextRowKey = res.NextPartitionKey, res.NextRowKey
	}
}

func TestQueryPageSize(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	if err := m.CreateTable(ctx, "tbl"); err != nil {
		t.Fatal(err)
	}

	keys := func(i int) (string, string) {
		pk := "a"
		if i >= 1000 {
			pk = "b"
		}

		return pk, fmt.Sprintf("%04d", i)
	}

	for i := 1000; i >= 0; i-- {
		pk, rk := keys(i)
		seed(t, m, "tbl", pk, rk, nil)
	}

	checkPages := func(t *testing.T, opts driver.QueryOptions, start int, sizes []int) {
		t.Helper()

		for page, size := range sizes {
			res, err := m.QueryEntities(ctx, "tbl", opts)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Entities) != size {
				t.Fatalf("page %d has %d entities, want %d", page+1, len(res.Entities), size)
			}

			for i, entity := range res.Entities {
				pk, rk := keys(start + i)
				if entity["PartitionKey"] != pk || entity["RowKey"] != rk {
					t.Fatalf("page %d entity %d has keys %v/%v, want %s/%s",
						page+1, i, entity["PartitionKey"], entity["RowKey"], pk, rk)
				}
			}
			start += size

			var nextPK, nextRK string
			if page+1 < len(sizes) {
				nextPK, nextRK = keys(start)
			}
			if res.NextPartitionKey != nextPK || res.NextRowKey != nextRK {
				t.Fatalf("page %d continues at %q/%q, want %q/%q", page+1,
					res.NextPartitionKey, res.NextRowKey, nextPK, nextRK)
			}

			opts.NextPartitionKey, opts.NextRowKey = res.NextPartitionKey, res.NextRowKey
		}
	}

	cases := []struct {
		name  string
		opts  driver.QueryOptions
		start int
		sizes []int
	}{
		{"default", driver.QueryOptions{}, 0, []int{1000, 1}},
		{"above maximum", driver.QueryOptions{Top: 5000}, 0, []int{1000, 1}},
		{"exact maximum", driver.QueryOptions{Top: 1000}, 0, []int{1000, 1}},
		{"below maximum", driver.QueryOptions{Top: 500}, 0, []int{500, 500, 1}},
		{"negative top", driver.QueryOptions{Top: -1}, 0, []int{1000, 1}},
		{"exact fit", driver.QueryOptions{Filter: "RowKey ge '0001'"}, 1, []int{1000}},
		{"exact fit before filtered row", driver.QueryOptions{Filter: "PartitionKey eq 'a'"}, 0, []int{1000}},
		{"smaller result", driver.QueryOptions{Filter: "RowKey ge '0002'"}, 2, []int{999}},
		{"empty result", driver.QueryOptions{Filter: "RowKey eq 'missing'"}, 0, []int{0}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checkPages(t, tc.opts, tc.start, tc.sizes)
		})
	}

	seed(t, m, "tbl", "a", "0999-extra", nil)
	t.Run("filtered page boundary", func(t *testing.T) {
		opts := driver.QueryOptions{Filter: "RowKey ne '0999-extra'", Select: "PartitionKey,RowKey"}
		checkPages(t, opts, 0, []int{1000, 1})
	})
}

func TestTableRefusals(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	if err := m.CreateTable(ctx, "people"); err != nil {
		t.Fatal(err)
	}

	batch := func(n int) func() error {
		return func() error {
			_, err := m.ApplyBatch(ctx, "people", make([]driver.BatchOp, n))
			return err
		}
	}

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "table name", Reason: "InvalidResourceName", Message: "The specified resource name contains invalid characters.",
			Call: func() error { return m.CreateTable(ctx, "acct/a_b") }},
		{Name: "empty batch", Message: "empty change set", Call: batch(0)},
		{Name: "large batch", Message: "change set exceeds 100 operations", Call: batch(101)},
	})
}

func TestCheckTable(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	if err := m.CreateTable(ctx, "people"); err != nil {
		t.Fatal(err)
	}

	if err := errors.Join(m.CheckTable(ctx, "people"), m.CheckTableACL(ctx, "people")); err != nil {
		t.Errorf("existing table: %v", err)
	}

	if err := m.CheckTable(ctx, "ghosts"); !errors.Is(err, driver.ErrTableNotFound) {
		t.Errorf("missing table: err = %v, want ErrTableNotFound", err)
	}

	if err := m.CheckTableACL(ctx, "ghosts"); cerrors.ReasonOf(err) != "TableNotFound" {
		t.Errorf("policies of a missing table: err = %v, want TableNotFound", err)
	}
}

// TestDropNullProperties covers #2581 (AZ-304): null properties and their type
// annotations are dropped on insert, merge, and replace.
func TestDropNullProperties(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	if err := m.CreateTable(ctx, "nums"); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	seed(t, m, "nums", "p", "1", driver.Entity{
		"keep":                 "ok",
		"nul":                  nil,
		"typedNull":            nil,
		"typedNull@odata.type": edmInt64,
	})

	ent, err := m.GetEntity(ctx, "nums", "p", "1")
	if err != nil {
		t.Fatalf("GetEntity: %v", err)
	}

	if ent["keep"] != "ok" {
		t.Errorf("keep = %v, want ok", ent["keep"])
	}

	for _, dropped := range []string{"nul", "typedNull", "typedNull@odata.type"} {
		if _, exists := ent[dropped]; exists {
			t.Errorf("property %q present in %#v, want absent", dropped, ent)
		}
	}

	// Replace with a null property also omits it.
	if _, err := m.UpdateEntity(ctx, "nums", "p", "1", driver.Entity{
		"PartitionKey": "p", "RowKey": "1", "fresh": "yes", "gone": nil,
	}, driver.UpdateModeReplace, ""); err != nil {
		t.Fatalf("replace: %v", err)
	}

	ent, err = m.GetEntity(ctx, "nums", "p", "1")
	if err != nil {
		t.Fatalf("GetEntity after replace: %v", err)
	}

	if _, exists := ent["gone"]; exists {
		t.Errorf("property %q present after replace in %#v, want absent", "gone", ent)
	}
}

// TestMergeDropsStaleTypeAnnotation covers #2581 (AZ-305): merging a property
// without an @odata.type drops any prior type annotation for that property,
// while leaving unrelated properties and explicit annotations intact.
func TestMergeDropsStaleTypeAnnotation(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	if err := m.CreateTable(ctx, "nums"); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	seed(t, m, "nums", "p", "2", driver.Entity{
		"big":             "5",
		"big@odata.type":  edmInt64,
		"keep":            "10",
		"keep@odata.type": edmInt64,
	})

	// Merging an unrelated property leaves existing typed properties alone.
	if _, err := m.UpdateEntity(ctx, "nums", "p", "2", driver.Entity{
		"PartitionKey": "p", "RowKey": "2", "note": "hi",
	}, driver.UpdateModeMerge, ""); err != nil {
		t.Fatalf("unrelated merge: %v", err)
	}

	ent, err := m.GetEntity(ctx, "nums", "p", "2")
	if err != nil {
		t.Fatalf("GetEntity after unrelated merge: %v", err)
	}

	if ent["big@odata.type"] != edmInt64 || ent["keep@odata.type"] != edmInt64 {
		t.Errorf("unrelated merge altered annotations: %#v", ent)
	}

	// Merging "big" with a plain string drops the stale Edm.Int64 annotation.
	if _, err := m.UpdateEntity(ctx, "nums", "p", "2", driver.Entity{
		"PartitionKey": "p", "RowKey": "2", "big": "hello",
	}, driver.UpdateModeMerge, ""); err != nil {
		t.Fatalf("type-changing merge: %v", err)
	}

	ent, err = m.GetEntity(ctx, "nums", "p", "2")
	if err != nil {
		t.Fatalf("GetEntity after type-changing merge: %v", err)
	}

	if ent["big"] != "hello" {
		t.Errorf("big = %#v, want \"hello\"", ent["big"])
	}

	if _, exists := ent["big@odata.type"]; exists {
		t.Errorf("stale big@odata.type survived merge: %#v", ent)
	}

	if n, ok := ent["keep"].(int64); !ok || n != 10 || ent["keep@odata.type"] != edmInt64 {
		t.Errorf("unrelated typed property keep altered: %#v", ent)
	}

	// Merging "keep" with an explicit annotation keeps and applies it.
	if _, err := m.UpdateEntity(ctx, "nums", "p", "2", driver.Entity{
		"PartitionKey": "p", "RowKey": "2", "keep": "99", "keep@odata.type": edmInt64,
	}, driver.UpdateModeMerge, ""); err != nil {
		t.Fatalf("annotated merge: %v", err)
	}

	ent, err = m.GetEntity(ctx, "nums", "p", "2")
	if err != nil {
		t.Fatalf("GetEntity after annotated merge: %v", err)
	}

	if n, ok := ent["keep"].(int64); !ok || n != 99 || ent["keep@odata.type"] != edmInt64 {
		t.Errorf("annotated merge failed: %#v", ent)
	}
}

func TestMergeNativeInt64RetainsEDMAnnotation(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	if err := m.CreateTable(ctx, "typed"); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	seed(t, m, "typed", "p", "r", driver.Entity{
		"Amount":            "5",
		"Amount@odata.type": edmInt64,
	})

	if _, err := m.UpdateEntity(ctx, "typed", "p", "r", driver.Entity{
		"Amount": int64(6),
	}, driver.UpdateModeMerge, "*"); err != nil {
		t.Fatalf("UpdateEntity merge int64: %v", err)
	}

	got, err := m.GetEntity(ctx, "typed", "p", "r")
	if err != nil {
		t.Fatalf("GetEntity: %v", err)
	}

	if got["Amount"] != int64(6) {
		t.Errorf("Amount = %#v (%T), want int64(6)", got["Amount"], got["Amount"])
	}

	if got["Amount@odata.type"] != "Edm.Int64" {
		t.Errorf("Amount@odata.type = %#v, want Edm.Int64", got["Amount@odata.type"])
	}
}

func TestMergeNativeDateTimeAndBinaryRetainEDMAnnotations(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	if err := m.CreateTable(ctx, "typed2"); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	initialTime := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	updatedTime := time.Date(2027, 6, 7, 8, 9, 10, 0, time.UTC)
	updatedBytes := []byte("new-bytes")

	seed(t, m, "typed2", "p", "r", driver.Entity{
		"When":             initialTime.Format(time.RFC3339Nano),
		"When@odata.type":  "Edm.DateTime",
		"Blob":             "b2xk",
		"Blob@odata.type":  "Edm.Binary",
		"Plain":            "5",
		"Plain@odata.type": edmInt64,
	})

	if _, err := m.UpdateEntity(ctx, "typed2", "p", "r", driver.Entity{
		"When":  updatedTime,
		"Blob":  updatedBytes,
		"Plain": "five",
	}, driver.UpdateModeMerge, "*"); err != nil {
		t.Fatalf("UpdateEntity merge: %v", err)
	}

	got, err := m.GetEntity(ctx, "typed2", "p", "r")
	if err != nil {
		t.Fatalf("GetEntity: %v", err)
	}

	if got["When@odata.type"] != "Edm.DateTime" {
		t.Errorf("When@odata.type = %#v, want Edm.DateTime", got["When@odata.type"])
	}
	if wt, ok := got["When"].(time.Time); !ok || !wt.Equal(updatedTime) {
		t.Errorf("When = %#v (%T), want %v", got["When"], got["When"], updatedTime)
	}

	if got["Blob@odata.type"] != "Edm.Binary" {
		t.Errorf("Blob@odata.type = %#v, want Edm.Binary", got["Blob@odata.type"])
	}
	if bb, ok := got["Blob"].([]byte); !ok || !bytes.Equal(bb, updatedBytes) {
		t.Errorf("Blob = %#v (%T), want %q", got["Blob"], got["Blob"], updatedBytes)
	}

	if _, exists := got["Plain@odata.type"]; exists {
		t.Errorf("Plain@odata.type should be dropped for plain string merge, got %#v", got["Plain@odata.type"])
	}
	if got["Plain"] != "five" {
		t.Errorf("Plain = %#v, want \"five\"", got["Plain"])
	}
}
