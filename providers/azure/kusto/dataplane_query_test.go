package kusto

import (
	"context"
	"reflect"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

const createTyped = ".create table Typed (l:long, i:int, s:string, r:real, b:bool, t:datetime, d:dynamic, g:guid, n:decimal, p:timespan)"

func query(t *testing.T, m *Mock, csl string) *driver.Table {
	t.Helper()

	out, err := m.RunQuery(context.Background(), testDatabase(), csl)
	if err != nil {
		t.Fatalf("%s: %v", csl, err)
	}

	return out
}

// TestIngestedRowsSurviveSnapshot ingests a value of every type and reads the
// rows back, also from a restored provider. The long is larger than a JSON
// number holds exactly as a float.
func TestIngestedRowsSurviveSnapshot(t *testing.T) {
	ctx := context.Background()
	src := newDatabaseMock(t)
	mustRun(t, src, createTyped)

	ingested := mustRun(t, src, `.ingest inline into table Typed with (format='csv') <| 9007199254740993,7,"a,b",1.5,true,2026-03-01 10:00:00,`+
		`"{""k"":1}",0F8FAD5B-D9CB-469F-A165-70867728950E,12.30,1.02:03:04`+"\n"+`x,x,,x,x,x,{,x,x,x`)
	if len(ingested[0].Rows) != 1 || len(ingested[0].Rows[0]) != len(ingested[0].Columns) {
		t.Fatalf(".ingest inline = %+v, want one extent", ingested)
	}

	want := [][]any{
		{
			int64(9007199254740993), int64(7), "a,b", 1.5, true, "2026-03-01T10:00:00Z",
			`{"k":1}`, "0f8fad5b-d9cb-469f-a165-70867728950e", "12.30", "1.02:03:04",
		},
		{nil, nil, "", nil, nil, nil, nil, nil, nil, nil},
	}

	if got := query(t, src, "Typed").Rows; !reflect.DeepEqual(got, want) {
		t.Fatalf("rows = %v, want %v", got, want)
	}

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst, _ := newTestMock()
	if err := dst.Restore(ctx, seg); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	if got := query(t, dst, " ['typed'] ; ").Rows; !reflect.DeepEqual(got, want) {
		t.Fatalf("restored rows = %v, want %v", got, want)
	}

	mustRun(t, dst, ".ingest inline into table Typed <| 1")

	if got := query(t, dst, "Typed").Rows; len(got) != 3 || got[2][0] != int64(1) || got[2][1] != nil || got[2][2] != "" {
		t.Fatalf("rows after another ingest = %v", got)
	}
}

func TestIngestErrors(t *testing.T) {
	m := newDatabaseMock(t)
	mustRun(t, m, ".create table T (a:long, b:long)")

	invalid := []string{
		".ingest inline into table T",
		".ingest inline into table <| 1,2",
		".ingest inline into table T with (format='json') <| {}",
		".ingest inline into table T with (format='csv', ignoreFirstRecord=true) <| a,b",
		".ingest inline into table T <| 1,2\n3",
	}
	for _, command := range invalid {
		_, err := run(m, command)
		assertCode(t, command, err, cerrors.InvalidArgument)
	}

	_, err := run(m, ".ingest inline into table Missing <| 1")
	assertCode(t, "ingest into a missing table", err, cerrors.NotFound)

	if rows := query(t, m, "T").Rows; len(rows) != 0 {
		t.Fatalf("a refused ingest stored %v", rows)
	}
}

func TestQueryErrors(t *testing.T) {
	ctx := context.Background()
	m := newDatabaseMock(t)

	_, err := m.RunQuery(ctx, testDatabase(), "Missing")
	assertCode(t, "query of a missing table", err, cerrors.InvalidArgument)

	for _, csl := range []string{"T | count", "print 1", "", "T; T"} {
		_, err := m.RunQuery(ctx, testDatabase(), csl)
		assertCode(t, csl, err, cerrors.Unimplemented)
	}
}
