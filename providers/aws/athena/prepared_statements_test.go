package athena

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/athena/driver"
)

func TestPreparedStatementSnapshotAndWorkGroupDelete(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	requireNoError(t, m.CreateWorkGroup(ctx, driver.WorkGroup{Name: "wg"}), "CreateWorkGroup")
	requireNoError(t, m.CreatePreparedStatement(ctx, driver.PreparedStatement{
		StatementName: "stmt", WorkGroup: "wg", QueryStatement: "SELECT ?",
	}), "CreatePreparedStatement")

	snap, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err, "Snapshot")

	restored := newMock(t)
	requireNoError(t, restored.Restore(ctx, snap), "Restore")

	got, err := restored.GetPreparedStatement(ctx, "wg", "stmt")
	requireNoError(t, err, "Get after restore")

	if got.QueryStatement != "SELECT ?" || got.LastModifiedTime.IsZero() {
		t.Fatalf("restored statement wrong: %+v", got)
	}

	if err = m.DeleteWorkGroup(ctx, "wg", false); err == nil {
		t.Fatal("non-recursive delete of a workgroup with prepared statements must fail")
	}

	requireNoError(t, m.DeleteWorkGroup(ctx, "wg", true), "recursive delete")

	requireNoError(t, m.CreateWorkGroup(ctx, driver.WorkGroup{Name: "wg"}), "recreate")

	if _, _, err = m.ListPreparedStatements(ctx, "wg", driver.Pagination{}); err != nil {
		t.Fatalf("list: %v", err)
	}

	items, _, _ := m.ListPreparedStatements(ctx, "wg", driver.Pagination{})
	if len(items) != 0 {
		t.Fatalf("recursive delete left statements behind: %v", items)
	}
}

func TestLiteralSelectResults(t *testing.T) {
	res, ok := literalSelectResults("select 1, 'it''s', null, true;")
	if !ok || len(res.Rows) != 2 || len(res.ColumnInfo) != 4 || res.ColumnInfo[0].Name != "_col0" {
		t.Fatalf("unexpected result: %+v ok=%v", res, ok)
	}

	if res.Rows[1].Data[1].VarCharValue != "it's" {
		t.Fatalf("quote unescape: %+v", res.Rows[1])
	}

	for _, q := range []string{"SELECT * FROM t", "SELECT now()", "SELECTx 1", "SELECT 'a"} {
		if _, ok = literalSelectResults(q); ok {
			t.Fatalf("%q must not evaluate", q)
		}
	}
}
