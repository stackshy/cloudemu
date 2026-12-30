package kusto

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

func TestEncodeV1(t *testing.T) {
	tables := []driver.Table{{
		Columns: []driver.Column{{Name: "id", Type: driver.TypeLong}, {Name: "name", Type: driver.TypeString}},
		Rows:    [][]any{{int64(1), "a"}},
	}}

	out := encodeV1(tables)
	if len(out.Tables) != 1 {
		t.Fatalf("tables = %d, want 1", len(out.Tables))
	}

	tbl := out.Tables[0]
	if tbl.TableName != "Table_0" {
		t.Errorf("TableName = %q, want Table_0", tbl.TableName)
	}

	if tbl.Columns[0].DataType != "Int64" || tbl.Columns[0].ColumnType != "long" {
		t.Errorf("column 0 = %+v, want Int64/long", tbl.Columns[0])
	}
}

func TestEncodeV1EmptyRows(t *testing.T) {
	out := encodeV1([]driver.Table{{Columns: []driver.Column{{Name: "x", Type: driver.TypeLong}}}})
	if out.Tables[0].Rows == nil {
		t.Fatal("empty Rows must encode as [], not null")
	}
}
