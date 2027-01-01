package kql_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/providers/azure/kusto/kql"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

func TestParseColumnType(t *testing.T) {
	cases := []struct {
		in   string
		want driver.ColumnType
		ok   bool
	}{
		{"long", driver.TypeLong, true},
		{"Int64", driver.TypeLong, true},
		{"System.Int64", driver.TypeLong, true},
		{"int", driver.TypeInt, true},
		{"string", driver.TypeString, true},
		{"  REAL ", driver.TypeReal, true},
		{"boolean", driver.TypeBool, true},
		{"datetime", driver.TypeDateTime, true},
		{"dynamic", driver.TypeDynamic, true},
		{"guid", driver.TypeGUID, true},
		{"nope", "", false},
	}

	for _, c := range cases {
		got, ok := kql.ParseColumnType(c.in)
		if ok != c.ok || got != c.want {
			t.Errorf("ParseColumnType(%q) = (%q,%v), want (%q,%v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestParseColumnList(t *testing.T) {
	cols, err := kql.ParseColumnList("(id:long, name:string, ts:datetime)")
	if err != nil {
		t.Fatalf("ParseColumnList: %v", err)
	}

	want := []driver.Column{
		{Name: "id", Type: driver.TypeLong},
		{Name: "name", Type: driver.TypeString},
		{Name: "ts", Type: driver.TypeDateTime},
	}

	if len(cols) != len(want) {
		t.Fatalf("got %d columns, want %d", len(cols), len(want))
	}

	for i := range want {
		if cols[i] != want[i] {
			t.Errorf("col[%d] = %+v, want %+v", i, cols[i], want[i])
		}
	}
}

func TestParseColumnListNoParens(t *testing.T) {
	cols, err := kql.ParseColumnList("id:long, name:string")
	if err != nil {
		t.Fatalf("ParseColumnList without parens: %v", err)
	}

	if len(cols) != 2 {
		t.Fatalf("got %d columns, want 2", len(cols))
	}
}

func TestParseColumnListErrors(t *testing.T) {
	cases := []string{
		"()",
		"(id)",
		"(id:bogustype)",
		"(:long)",
		"(id:long, id:string)",
	}

	for _, c := range cases {
		if _, err := kql.ParseColumnList(c); err == nil {
			t.Errorf("ParseColumnList(%q) = nil error, want error", c)
		}
	}
}

func TestCSLSchema(t *testing.T) {
	cols := []driver.Column{
		{Name: "id", Type: driver.TypeLong},
		{Name: "name", Type: driver.TypeString},
	}

	if got := kql.CSLSchema(cols); got != "id:long,name:string" {
		t.Errorf("CSLSchema = %q, want %q", got, "id:long,name:string")
	}
}
