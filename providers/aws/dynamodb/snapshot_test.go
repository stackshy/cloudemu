package dynamodb

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

// TestTransactTokenWindowSnapshot restores a table and retries a transaction
// with the token it was committed with. Within 10 minutes of the commit, by
// the provider clock, nothing is written; later it is a new transaction.
func TestTransactTokenWindowSnapshot(t *testing.T) {
	ctx := context.Background()
	add := func(by int) []driver.TransactOp {
		return []driver.TransactOp{{
			Kind: driver.TransactUpdate, Table: "t", Key: map[string]any{"pk": "counter"},
			UpdateExpression: "ADD hits :n", ExprValues: map[string]any{":n": by},
		}}
	}
	wantHits := func(m *Mock, want string) {
		t.Helper()

		item, err := m.GetItem(ctx, "t", map[string]any{"pk": "counter"})
		e2eRequireNoErr(t, err)

		if got := fmt.Sprint(item["hits"]); got != want {
			t.Errorf("hits = %s, want %s", got, want)
		}
	}

	src, clk := newMock()
	newHashTable(src, "t")
	e2eRequireNoErr(t, src.TransactWrite(ctx, add(1), "token"))
	clk.Advance(5 * time.Minute)

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	e2eRequireNoErr(t, err)

	dst, dstClock := newMock()
	dstClock.Advance(9 * time.Minute)
	e2eRequireNoErr(t, dst.Restore(ctx, seg))

	e2eRequireNoErr(t, dst.TransactWrite(ctx, add(1), "token"))
	wantHits(dst, "1")

	if err := dst.TransactWrite(ctx, add(2), "token"); cerrors.ReasonOf(err) != driver.ReasonIdempotentParameterMismatch {
		t.Errorf("same token, other request = %v, want IdempotentParameterMismatch", err)
	}

	dstClock.Advance(2 * time.Minute)
	e2eRequireNoErr(t, dst.TransactWrite(ctx, add(1), "token"))
	wantHits(dst, "2")
}

// TestSnapshotKeepsAttributeTypes restores an item that has every attribute
// type. The item, its copy in a backup and its stream records keep them, and a
// set still takes an element.
func TestSnapshotKeepsAttributeTypes(t *testing.T) {
	ctx := context.Background()
	key := map[string]any{"pk": []byte("key")}
	item := map[string]any{
		"pk": []byte("key"), "s": "text", "n": expr.Number("12345678901234567890.5"), "bool": true, "null": nil,
		"b": []byte("hello"), "ss": expr.StringSet{"a", "b"}, "ns": expr.NumberSet{"1", "2.5"},
		"bs":   expr.BinarySet{[]byte("hi"), []byte("ho")},
		"map":  map[string]any{"b": []byte("x"), "ns": expr.NumberSet{"3"}},
		"list": []any{[]byte("y"), expr.StringSet{"c"}, map[string]any{"bs": expr.BinarySet{[]byte("z")}}},
	}

	src, _ := newMock()
	newHashTable(src, "t")
	e2eRequireNoErr(t, src.UpdateStreamConfig(ctx, "t", driver.StreamConfig{Enabled: true, ViewType: "NEW_AND_OLD_IMAGES"}))
	e2eRequireNoErr(t, src.PutItem(ctx, "t", item))

	backup, err := src.CreateBackup(ctx, "t", "b")
	e2eRequireNoErr(t, err)
	e2eRequireNoErr(t, src.DeleteItem(ctx, "t", key))
	e2eRequireNoErr(t, src.PutItem(ctx, "t", item))

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	e2eRequireNoErr(t, err)

	dst, _ := newMock()
	e2eRequireNoErr(t, dst.Restore(ctx, seg))
	e2eRequireNoErr(t, dst.RestoreTableFromBackup(ctx, backup.BackupArn, "from-backup"))

	for _, table := range []string{"t", "from-backup"} {
		got, err := dst.GetItem(ctx, table, key)
		e2eRequireNoErr(t, err)

		if !reflect.DeepEqual(got, item) {
			t.Errorf("item of %s = %#v, want %#v", table, got, item)
		}
	}

	want, err := src.GetStreamRecords(ctx, "t", 0, "")
	e2eRequireNoErr(t, err)

	records, err := dst.GetStreamRecords(ctx, "t", 0, "")
	e2eRequireNoErr(t, err)

	if len(records.Records) != 3 || !reflect.DeepEqual(records.Records, want.Records) {
		t.Errorf("stream records = %#v, want %#v", records.Records, want.Records)
	}
}
