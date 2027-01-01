package driver_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

func TestColumnTypeDataType(t *testing.T) {
	cases := map[driver.ColumnType]string{
		driver.TypeString:   "String",
		driver.TypeLong:     "Int64",
		driver.TypeInt:      "Int32",
		driver.TypeReal:     "Double",
		driver.TypeBool:     "Boolean",
		driver.TypeDateTime: "DateTime",
		driver.TypeDynamic:  "Object",
		driver.TypeGUID:     "Guid",
	}

	for typ, want := range cases {
		if got := typ.DataType(); got != want {
			t.Errorf("%q.DataType() = %q, want %q", typ, got, want)
		}
	}
}
